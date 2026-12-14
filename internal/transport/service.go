package transport

import (
	"context"
	"crypto/cipher"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	tun "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/x/list"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/store"
	"portrait/internal/topology"
)

// Options configures Portrait's unified QUIC + MagicConn transport Service.
type Options struct {
	Identity           *pcrypto.NodeIdentity
	NetworkKey         []byte
	ListenAddr         string
	Seeds              []string
	CRDT               *topology.CRDT
	Store              *store.Store
	OnTopologyChange   func()
	OnTelemetry        func()
	OnNATInfo          func(NATInfo)
	STUNServers        []string
	DisableRoamMonitor bool
}

// DataplaneStatus is the local overlay and TUN state published in telemetry.
type DataplaneStatus struct {
	Running         bool
	Error           string
	ConnectionStats map[string]topology.ConnectionTraffic
	TUNDevice       string
	TUNError        string
	Services        []string
	// ShellLocked and ShellSessions describe the local terminal service.
	ShellLocked   bool
	ShellSessions []topology.ShellSession
}

// Service is Portrait's unified transport layer: a single UDP socket wrapped in
// MagicConn beneath one end-to-end mTLS QUIC session per peer.
type Service struct {
	opts        Options
	serverTLS   *tls.Config
	clientTLS   *tls.Config
	discoAEAD   cipher.AEAD
	relayMACKey []byte

	listenAddr string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	wg     sync.WaitGroup
	closed atomic.Bool

	magic         *magicConn
	quicTransport *quic.Transport
	quicListener  *quic.Listener

	mu          sync.RWMutex
	peers       map[string]*peerSession
	dialing     map[string]chan struct{}
	seeds       []string
	telemetry   map[string]topology.NodeTelemetry
	seenTelSeq  map[string]uint64
	localTel    topology.NodeTelemetry
	telSeq      atomic.Uint64
	blockDirect map[string]bool

	dataAcceptCh chan inboundDataStream
	dialWake     chan struct{}
	roamWake     chan struct{}

	discoMu        sync.Mutex
	discoPending   map[string]pendingDisco
	reverseProbeAt map[string]time.Time

	netMu             sync.RWMutex
	natInfo           NATInfo
	udpConn           *net.UDPConn
	uplinkIndex       int
	candidates        []string
	observedEndpoints []string
	observedBy        map[string]string

	stunMu      sync.Mutex
	stunPending map[[12]byte]chan stunResult
	natRefresh  sync.Mutex

	roamMu       sync.Mutex
	roamMonitor  tun.NetworkUpdateMonitor
	roamCallback *list.Element[tun.NetworkUpdateCallback]
	ifFinder     *control.DefaultInterfaceFinder
	ifMonitor    tun.DefaultInterfaceMonitor
	ifCallback   *list.Element[tun.DefaultInterfaceUpdateCallback]
}

// New validates dependencies and creates a unified transport Service.
func New(opts Options) (*Service, error) {
	if opts.Identity == nil || len(opts.NetworkKey) != pcrypto.NetworkKeySize || opts.CRDT == nil {
		return nil, errors.New("transport: identity, networkKey, and crdt are required")
	}
	serverTLS, clientTLS, err := pcrypto.NewIdentityTLSConfigs(opts.NetworkKey, opts.Identity, meshALPN)
	if err != nil {
		return nil, fmt.Errorf("transport: tls config: %w", err)
	}
	discoKey := pcrypto.DeriveBytes(opts.NetworkKey, "portrait:disco-v1")
	discoAEAD, err := newDiscoAEAD(discoKey)
	if err != nil {
		return nil, fmt.Errorf("transport: disco cipher: %w", err)
	}
	relayMACKey := pcrypto.DeriveBytes(opts.NetworkKey, "portrait:relay-mac-v1")

	seeds := make([]string, 0, len(opts.Seeds))
	for _, raw := range opts.Seeds {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			seeds = append(seeds, trimmed)
		}
	}

	svc := &Service{
		opts:           opts,
		serverTLS:      serverTLS,
		clientTLS:      clientTLS,
		discoAEAD:      discoAEAD,
		relayMACKey:    relayMACKey,
		done:           make(chan struct{}),
		peers:          make(map[string]*peerSession),
		dialing:        make(map[string]chan struct{}),
		seeds:          seeds,
		telemetry:      make(map[string]topology.NodeTelemetry),
		seenTelSeq:     make(map[string]uint64),
		blockDirect:    make(map[string]bool),
		dataAcceptCh:   make(chan inboundDataStream, 128),
		dialWake:       make(chan struct{}, 1),
		roamWake:       make(chan struct{}, 1),
		discoPending:   make(map[string]pendingDisco),
		reverseProbeAt: make(map[string]time.Time),
		stunPending:    make(map[[12]byte]chan stunResult),
		localTel: topology.NodeTelemetry{
			NodeID:       opts.Identity.NodeID,
			Online:       true,
			LastSeenUnix: time.Now().Unix(),
			PeerRTTMs:    make(map[string]int64),
		},
	}
	// Telemetry sequence numbers must keep increasing across restarts, or
	// peers that remember an older, higher sequence drop every new update.
	svc.telSeq.Store(uint64(time.Now().UnixNano()))
	return svc, nil
}

// Start binds the single UDP socket, starts MagicConn + QUIC, and launches
// background discovery, NAT detection, and roaming monitors.
func (s *Service) Start(parentCtx context.Context) error {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.ctx = ctx
	s.cancel = cancel

	bindAddr := strings.TrimSpace(s.opts.ListenAddr)
	if bindAddr == "" {
		bindAddr = "0.0.0.0:0"
	}
	udpAddr, err := net.ResolveUDPAddr("udp", bindAddr)
	if err != nil {
		cancel()
		return fmt.Errorf("transport: resolve listen addr %q: %w", bindAddr, err)
	}
	udpConn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		cancel()
		return fmt.Errorf("transport: listen udp %q: %w", bindAddr, err)
	}
	_ = udpConn.SetReadBuffer(4 << 20)
	_ = udpConn.SetWriteBuffer(4 << 20)

	bound := udpConn.LocalAddr().(*net.UDPAddr)
	s.listenAddr = bound.String()
	s.udpConn = udpConn

	magic, err := newMagicConn(udpConn, s.opts.Identity.NodeID, s.relayMACKey)
	if err != nil {
		_ = udpConn.Close()
		cancel()
		return err
	}
	magic.onSTUN = s.handleSTUNPacket
	magic.onDisco = s.handleDiscoPacket
	magic.onUnverifiedDirect = func(_ string, addr *net.UDPAddr) {
		_, _ = s.sendDiscoPing(addr, nil)
	}
	magic.isPeerDirectBlocked = s.isPeerDirectBlocked
	magic.selectBestRelay = s.selectBestRelay
	magic.start()
	s.magic = magic

	localCandidates := localUDPCandidates(bound)
	s.netMu.Lock()
	s.candidates = localCandidates
	s.natInfo = NATInfo{
		Type:          topology.MeshNATUnknown,
		UDPPort:       bound.Port,
		BehindNAT:     true,
		LocalEndpoint: firstString(localCandidates),
	}
	s.netMu.Unlock()
	s.startRoamMonitor(ctx)
	s.pinUplink(udpConn)
	s.updateLocalTelemetryCandidates()

	qt := &quic.Transport{Conn: magic}
	ln, err := qt.Listen(s.serverTLS, defaultQUICConfig())
	if err != nil {
		s.stopRoamMonitor()
		_ = magic.Close()
		_ = qt.Close()
		cancel()
		return fmt.Errorf("transport: listen quic: %w", err)
	}
	s.quicTransport = qt
	s.quicListener = ln

	s.wg.Add(1)
	go s.acceptQUICLoop(ctx, ln)
	s.wg.Add(1)
	go s.maintenanceLoop(ctx)
	s.wg.Add(1)
	go s.natLoop(ctx)
	s.wg.Add(1)
	go s.mappingLoop(ctx)
	return nil
}

// ListenAddr returns the bound UDP address (host:port).
func (s *Service) ListenAddr() string {
	return s.listenAddr
}

// Close shuts down all active sessions, the QUIC transport, MagicConn, and
// background loops.
func (s *Service) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(s.done)
	if s.cancel != nil {
		s.cancel()
	}
	s.stopRoamMonitor()

	s.mu.Lock()
	sessions := make([]*peerSession, 0, len(s.peers))
	for id, sess := range s.peers {
		sessions = append(sessions, sess)
		delete(s.peers, id)
	}
	s.mu.Unlock()
	for _, sess := range sessions {
		sess.close()
	}

	if s.quicListener != nil {
		_ = s.quicListener.Close()
	}
	if s.magic != nil {
		_ = s.magic.Close()
	}
	if s.quicTransport != nil {
		_ = s.quicTransport.Close()
	}
	s.wg.Wait()
	return nil
}

// AcceptStream implements overlay.StreamTransport.
func (s *Service) AcceptStream() (peerID string, conn net.Conn, err error) {
	select {
	case <-s.done:
		return "", nil, net.ErrClosed
	case item := <-s.dataAcceptCh:
		return item.peerID, item.conn, nil
	}
}

// OpenStream implements overlay.StreamTransport by opening a native QUIC stream
// over the peer's unified session, dialing on demand (direct or via relay) if
// no session is active yet.
func (s *Service) OpenStream(ctx context.Context, peerID string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.closed.Load() {
		return nil, net.ErrClosed
	}
	if peerID == "" || peerID == s.opts.Identity.NodeID {
		return nil, errors.New("transport: invalid peer id")
	}
	if sess := s.liveSession(peerID); sess != nil {
		stream, err := sess.openDataStream(ctx)
		if err == nil {
			return stream, nil
		}
		sess.close()
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.dialPeerQUIC(dialCtx, peerID); err != nil {
		return nil, err
	}
	if sess := s.liveSession(peerID); sess != nil {
		return sess.openDataStream(ctx)
	}
	return nil, fmt.Errorf("transport: no session to %s", peerID)
}

// ConnectedPeers implements overlay.StreamTransport.
func (s *Service) ConnectedPeers() []string {
	s.mu.RLock()
	out := make([]string, 0, len(s.peers))
	for id, sess := range s.peers {
		if !sess.isClosed() {
			out = append(out, id)
		}
	}
	s.mu.RUnlock()
	sort.Strings(out)
	return out
}

// DialPeer probes a peer's UDP address via encrypted Disco and establishes the
// mTLS QUIC session once the peer responds.
func (s *Service) DialPeer(ctx context.Context, addr string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.closed.Load() || s.magic == nil {
		return net.ErrClosed
	}
	udpAddr, err := net.ResolveUDPAddr("udp", strings.TrimSpace(addr))
	if err != nil {
		return err
	}
	res, err := s.probeAddrSync(ctx, udpAddr)
	if err != nil {
		return err
	}
	return s.dialPeerQUIC(ctx, res.peerID)
}

// AddSeeds registers additional bootstrap UDP addresses.
func (s *Service) AddSeeds(addrs []string) {
	s.mu.Lock()
	existing := make(map[string]struct{}, len(s.seeds))
	for _, addr := range s.seeds {
		existing[addr] = struct{}{}
	}
	for _, raw := range addrs {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			if _, ok := existing[trimmed]; !ok {
				existing[trimmed] = struct{}{}
				s.seeds = append(s.seeds, trimmed)
			}
		}
	}
	s.mu.Unlock()
	s.triggerDial()
}

// BroadcastEntries gossips CRDT mutations to all connected peers.
func (s *Service) BroadcastEntries(entries []topology.CRDTEntry) {
	if len(entries) == 0 {
		return
	}
	s.broadcastEntriesExcept(entries, "")
}

func (s *Service) broadcastEntriesExcept(entries []topology.CRDTEntry, excludeNodeID string) {
	if len(entries) == 0 {
		return
	}
	msg := controlMessage{
		Type:    ctrlEntries,
		Entries: entries,
	}
	for _, p := range s.snapshotSessions(excludeNodeID) {
		go func(peer *peerSession) {
			_ = peer.send(msg)
		}(p)
	}
}

// UpdateLocalTelemetry records local dataplane status and gossips telemetry.
func (s *Service) UpdateLocalTelemetry(status DataplaneStatus) {
	s.netMu.RLock()
	natInfo := s.natInfo
	candidates := append([]string(nil), s.candidates...)
	s.netMu.RUnlock()

	s.mu.RLock()
	rttMap := make(map[string]int64, len(s.peers))
	for id, p := range s.peers {
		if p.isClosed() {
			continue
		}
		rtt := p.rttMs.Load()
		if rtt <= 0 {
			rtt = 1
		}
		rttMap[id] = rtt
	}
	s.mu.RUnlock()

	now := time.Now()
	pathMap := make(map[string]topology.PeerPath, len(rttMap))
	for id, rtt := range rttMap {
		path := topology.PeerPath{Mode: topology.MeshPathRelayed}
		if s.magic != nil {
			st := s.magic.peerStatus(id, true, rtt, now)
			path = topology.PeerPath{Mode: st.Mode, RelayNodeID: st.RelayNodeID}
			if st.RTTMs > 0 {
				rttMap[id] = st.RTTMs
			}
		}
		pathMap[id] = path
	}

	s.mu.Lock()
	s.localTel = topology.NodeTelemetry{
		NodeID:           s.opts.Identity.NodeID,
		Online:           true,
		LastSeenUnix:     now.Unix(),
		PeerRTTMs:        rttMap,
		PeerPaths:        pathMap,
		TransportRunning: status.Running,
		TransportError:   status.Error,
		ConnectionStats:  cloneConnectionStats(status.ConnectionStats),
		TUNDevice:        status.TUNDevice,
		TUNError:         status.TUNError,
		MeshUDPPort:      natInfo.UDPPort,
		MeshCandidates:   candidates,
		NATType:          string(natInfo.Type),
		PublicEndpoint:   natInfo.PublicEndpoint,
		PortMapping:      natInfo.PortMapping,
		Services:         append([]string(nil), status.Services...),
		ShellLocked:      status.ShellLocked,
		ShellSessions:    append([]topology.ShellSession(nil), status.ShellSessions...),
	}
	s.mu.Unlock()
	s.publishLocalTelemetry()
}

// TelemetrySnapshot returns local and remotely gossiped node telemetry.
func (s *Service) TelemetrySnapshot() map[string]topology.NodeTelemetry {
	now := time.Now().Unix()
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]topology.NodeTelemetry, len(s.telemetry)+1)
	local := s.localTel
	local.Online = true
	local.LastSeenUnix = now
	out[s.opts.Identity.NodeID] = local

	for id, tel := range s.telemetry {
		copyTel := tel
		_, connected := s.peers[id]
		copyTel.Online = connected || (now-tel.LastSeenUnix) <= 25
		out[id] = copyTel
	}
	for id, peer := range s.peers {
		if peer.isClosed() {
			continue
		}
		tel, exists := out[id]
		if !exists {
			tel = topology.NodeTelemetry{NodeID: id}
		}
		tel.Online = true
		tel.LastSeenUnix = now
		out[id] = tel
	}
	return out
}

// StatusSnapshot returns the live local mesh and per-peer path status.
func (s *Service) StatusSnapshot() *topology.MeshStatus {
	now := time.Now()
	s.netMu.RLock()
	natInfo := s.natInfo
	s.netMu.RUnlock()

	status := &topology.MeshStatus{
		Self: topology.MeshSelfStatus{
			NodeID:         s.opts.Identity.NodeID,
			NATType:        natInfo.Type,
			PublicEndpoint: natInfo.PublicEndpoint,
			LocalEndpoint:  natInfo.LocalEndpoint,
			UDPPort:        natInfo.UDPPort,
			PortMapping:    natInfo.PortMapping,
			Uplink:         natInfo.Uplink,
			STUNReachable:  natInfo.STUNReachable,
		},
		Peers: make(map[string]topology.MeshPeerStatus),
	}
	if !natInfo.UpdatedAt.IsZero() {
		status.Self.UpdatedAt = natInfo.UpdatedAt.Unix()
	}

	peerIDs := make(map[string]struct{})
	for _, node := range s.opts.CRDT.Snapshot(nil).Nodes {
		if node.ID != s.opts.Identity.NodeID {
			peerIDs[node.ID] = struct{}{}
		}
	}
	s.mu.RLock()
	sessionOpen := make(map[string]bool, len(s.peers))
	sessionRTT := make(map[string]int64, len(s.peers))
	for id, sess := range s.peers {
		if !sess.isClosed() {
			peerIDs[id] = struct{}{}
			sessionOpen[id] = true
			sessionRTT[id] = sess.rttMs.Load()
		}
	}
	s.mu.RUnlock()

	for id := range peerIDs {
		if s.magic != nil {
			status.Peers[id] = s.magic.peerStatus(id, sessionOpen[id], sessionRTT[id], now)
		} else {
			status.Peers[id] = topology.MeshPeerStatus{NodeID: id, Mode: topology.MeshPathOffline}
		}
	}
	return status
}

// RefreshNetwork re-detects local interfaces/NAT and probes all peers so active
// QUIC sessions seamlessly migrate to the fastest path after a network change.
func (s *Service) RefreshNetwork(ctx context.Context) {
	if ctx == nil {
		ctx = s.ctx
	}
	if ctx == nil || s.closed.Load() {
		return
	}
	s.pinUplink(s.udpConn)
	if s.magic != nil {
		s.magic.resetDirectForRoam()
	}
	s.netMu.Lock()
	s.observedEndpoints = nil
	s.observedBy = nil
	s.netMu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.refreshNAT(ctx)
		for _, peer := range s.snapshotSessions("") {
			s.sendCallMeMaybe(peer.nodeID)
		}
		s.reconcilePeers()
		s.pingAllPeers()
		s.notifyStatus()
	}()
}

// SetBlockDirectPeer blocks or unblocks direct UDP traffic to/from peerID
// (forcing relay mode until unblocked). Useful for simulating symmetric NATs.
func (s *Service) SetBlockDirectPeer(peerID string, blocked bool) {
	s.mu.Lock()
	if blocked {
		s.blockDirect[peerID] = true
	} else {
		delete(s.blockDirect, peerID)
	}
	s.mu.Unlock()
	if blocked && s.magic != nil {
		s.magic.invalidateDirect(peerID)
	}
	if !blocked {
		s.probePeerCandidates(peerID)
	}
}

func (s *Service) isPeerDirectBlocked(peerID string) bool {
	s.mu.RLock()
	blocked := s.blockDirect[peerID]
	s.mu.RUnlock()
	return blocked
}

type relayCandidate struct {
	nodeID string
	addr   *net.UDPAddr
	hopRTT time.Duration
}

func (s *Service) selectBestRelay(targetID string) (string, *net.UDPAddr, bool) {
	if s.magic == nil {
		return "", nil, false
	}
	now := time.Now()
	s.mu.RLock()
	sessions := make([]*peerSession, 0, len(s.peers))
	for id, sess := range s.peers {
		if id == targetID || sess.isClosed() {
			continue
		}
		sessions = append(sessions, sess)
	}
	s.mu.RUnlock()

	candidates := make([]relayCandidate, 0, len(sessions))
	for _, sess := range sessions {
		addr, directRTT, ok := s.magic.directAddrOf(sess.nodeID, now)
		if !ok {
			continue
		}
		hopRTT := directRTT
		if hopRTT <= 0 {
			if ms := sess.rttMs.Load(); ms > 0 {
				hopRTT = time.Duration(ms) * time.Millisecond
			} else {
				hopRTT = 50 * time.Millisecond
			}
		}
		candidates = append(candidates, relayCandidate{nodeID: sess.nodeID, addr: addr, hopRTT: hopRTT})
	}
	return pickBestRelay(targetID, candidates, s.TelemetrySnapshot(), s.opts.CRDT)
}

func pickBestRelay(targetID string, candidates []relayCandidate, telemetry map[string]topology.NodeTelemetry, crdt *topology.CRDT) (string, *net.UDPAddr, bool) {
	targetTel := telemetry[targetID]

	// Rank candidate relays so a nearby NAT peer on the same LAN does not
	// hijack relay traffic from a node that can actually reach targetID:
	//   tier 0: candidate has a verified direct path to targetID (rank by total RTT)
	//   tier 1: candidate is publicly/cone reachable or advertises a static endpoint
	//   tier 2: any other directly connected peer (bootstrap fallback)
	var bestID string
	var bestAddr *net.UDPAddr
	bestTier := 3
	var bestRTT time.Duration
	for _, cand := range candidates {
		candTel := telemetry[cand.nodeID]
		tier := 2
		scoreRTT := cand.hopRTT
		if targetID != "" && (hasDirectPeerPath(candTel, targetID) || hasDirectPeerPath(targetTel, cand.nodeID)) {
			tier = 0
			if targetRTT := peerTelemetryRTT(candTel, targetID, targetTel, cand.nodeID); targetRTT > 0 {
				scoreRTT += targetRTT
			}
		} else if isLikelyRelayCapable(candTel, crdt, cand.nodeID) {
			tier = 1
		}
		if bestAddr == nil ||
			tier < bestTier ||
			(tier == bestTier && (scoreRTT < bestRTT || (scoreRTT == bestRTT && cand.nodeID < bestID))) {
			bestID = cand.nodeID
			bestAddr = cand.addr
			bestTier = tier
			bestRTT = scoreRTT
		}
	}
	return bestID, bestAddr, bestAddr != nil
}

func hasDirectPeerPath(tel topology.NodeTelemetry, peerID string) bool {
	if peerID == "" {
		return false
	}
	if path, ok := tel.PeerPaths[peerID]; ok && path.Mode == topology.MeshPathDirect {
		return true
	}
	return false
}

func peerTelemetryRTT(a topology.NodeTelemetry, aTarget string, b topology.NodeTelemetry, bTarget string) time.Duration {
	if ms, ok := a.PeerRTTMs[aTarget]; ok && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	if ms, ok := b.PeerRTTMs[bTarget]; ok && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 0
}

func isLikelyRelayCapable(tel topology.NodeTelemetry, crdt *topology.CRDT, nodeID string) bool {
	switch topology.MeshNATType(tel.NATType) {
	case topology.MeshNATPublic, topology.MeshNATCone:
		return true
	}
	if crdt != nil {
		if node, ok := crdt.GetNode(nodeID); ok && len(node.AdvertiseAddrs) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) liveSession(peerID string) *peerSession {
	s.mu.RLock()
	sess := s.peers[peerID]
	s.mu.RUnlock()
	if sess == nil || sess.isClosed() {
		return nil
	}
	return sess
}

func (s *Service) snapshotSessions(excludeNodeID string) []*peerSession {
	s.mu.RLock()
	out := make([]*peerSession, 0, len(s.peers))
	for id, sess := range s.peers {
		if id == excludeNodeID || sess.isClosed() {
			continue
		}
		out = append(out, sess)
	}
	s.mu.RUnlock()
	return out
}

func (s *Service) ensureSessionAsync(peerID string) {
	if peerID == "" || peerID == s.opts.Identity.NodeID || s.closed.Load() {
		return
	}
	if s.liveSession(peerID) != nil {
		return
	}
	s.mu.RLock()
	_, busy := s.dialing[peerID]
	s.mu.RUnlock()
	if busy {
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		err := s.dialPeerQUIC(ctx, peerID)
		if s.magic != nil {
			s.magic.setSessionError(peerID, err)
		}
	}()
}

func (s *Service) handleControlMessage(peer *peerSession, msg controlMessage) {
	switch msg.Type {
	case ctrlDigest:
		want, send := s.opts.CRDT.DiffDigest(msg.Digest)
		go func() {
			if len(send) > 0 {
				_ = peer.send(controlMessage{Type: ctrlEntries, Entries: send})
			}
			if len(want) > 0 {
				_ = peer.send(controlMessage{Type: ctrlWant, Keys: want})
			}
		}()

	case ctrlWant:
		entries := s.opts.CRDT.EntriesByKeys(msg.Keys)
		if len(entries) > 0 {
			go func() {
				_ = peer.send(controlMessage{Type: ctrlEntries, Entries: entries})
			}()
		}

	case ctrlEntries:
		applied, err := s.opts.CRDT.Merge(msg.Entries)
		if err != nil || len(applied) == 0 {
			return
		}
		if s.opts.Store != nil {
			_ = s.opts.Store.PutEntries(applied)
		}
		s.broadcastEntriesExcept(applied, peer.nodeID)
		if s.opts.OnTopologyChange != nil {
			s.opts.OnTopologyChange()
		}
		s.triggerDial()

	case ctrlTelemetry:
		if msg.Telemetry == nil || msg.OriginID == "" || msg.OriginID == s.opts.Identity.NodeID {
			return
		}
		s.mu.Lock()
		if prev, ok := s.seenTelSeq[msg.OriginID]; ok && msg.Seq <= prev {
			s.mu.Unlock()
			return
		}
		s.seenTelSeq[msg.OriginID] = msg.Seq
		tel := *msg.Telemetry
		tel.LastSeenUnix = time.Now().Unix()
		s.telemetry[msg.OriginID] = tel
		s.mu.Unlock()

		if s.magic != nil {
			if len(tel.MeshCandidates) > 0 {
				s.magic.mergeCandidates(msg.OriginID, tel.MeshCandidates)
			}
			s.magic.setNATMeta(msg.OriginID, tel.NATType, tel.PublicEndpoint)
		}
		if msg.TTL > 1 {
			fwd := msg
			fwd.TTL = msg.TTL - 1
			for _, other := range s.snapshotSessions(peer.nodeID) {
				if other.nodeID == msg.OriginID {
					continue
				}
				go func(target *peerSession) {
					_ = target.send(fwd)
				}(other)
			}
		}
		s.notifyStatus()
		if s.liveSession(msg.OriginID) == nil {
			s.triggerDial()
		}

	case ctrlCallMeMaybe:
		if s.magic != nil && len(msg.Candidates) > 0 {
			s.magic.mergeCandidates(peer.nodeID, msg.Candidates)
			s.probePeerCandidates(peer.nodeID)
		}

	case ctrlPing:
		go func() {
			_ = peer.send(controlMessage{Type: ctrlPong, Timestamp: msg.Timestamp})
		}()

	case ctrlPong:
		if msg.Timestamp > 0 {
			rtt := time.Since(time.Unix(0, msg.Timestamp)).Milliseconds()
			if rtt < 1 {
				rtt = 1
			}
			peer.rttMs.Store(rtt)
			s.notifyStatus()
		}
	}
}

func (s *Service) maintenanceLoop(ctx context.Context) {
	defer s.wg.Done()
	reconcileTicker := time.NewTicker(1500 * time.Millisecond)
	pingTicker := time.NewTicker(4 * time.Second)
	digestTicker := time.NewTicker(6 * time.Second)
	defer reconcileTicker.Stop()
	defer pingTicker.Stop()
	defer digestTicker.Stop()

	s.reconcilePeers()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.dialWake:
			s.reconcilePeers()
		case <-reconcileTicker.C:
			s.reconcilePeers()
		case <-pingTicker.C:
			s.pingAllPeers()
		case <-digestTicker.C:
			s.sendDigestToAllPeers()
		}
	}
}

func (s *Service) natLoop(ctx context.Context) {
	defer s.wg.Done()
	s.refreshNAT(ctx)
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refreshNAT(ctx)
		}
	}
}

func (s *Service) reconcilePeers() {
	if s.magic == nil || s.closed.Load() {
		return
	}
	now := time.Now()
	selfListen := s.ListenAddr()

	// 1. Probe bootstrap seeds so we learn their NodeID and direct UDP path.
	s.mu.RLock()
	seeds := append([]string(nil), s.seeds...)
	s.mu.RUnlock()
	for _, seed := range seeds {
		if seed == "" || seed == selfListen {
			continue
		}
		if owner := s.magic.peerByUDPAddr(seed); owner != "" {
			if _, _, directOK := s.magic.directAddrOf(owner, now); directOK && s.liveSession(owner) != nil {
				continue
			}
		}
		if udpAddr, err := net.ResolveUDPAddr("udp", seed); err == nil {
			_, _ = s.sendDiscoPing(udpAddr, nil)
		}
	}

	// 2. Uniformly reconcile every known CRDT peer without node-type special cases.
	snap := s.opts.CRDT.Snapshot(nil)
	telemetry := s.TelemetrySnapshot()
	for _, node := range snap.Nodes {
		if node.ID == s.opts.Identity.NodeID {
			continue
		}
		s.magic.mergeCandidates(node.ID, node.MeshDialAddrs())
		if tel, ok := telemetry[node.ID]; ok {
			if len(tel.MeshCandidates) > 0 {
				s.magic.mergeCandidates(node.ID, tel.MeshCandidates)
			}
			s.magic.setNATMeta(node.ID, tel.NATType, tel.PublicEndpoint)
		}

		_, _, directOK := s.magic.directAddrOf(node.ID, now)
		sess := s.liveSession(node.ID)
		if !directOK {
			s.probePeerCandidates(node.ID)
			if sess != nil {
				s.sendCallMeMaybe(node.ID)
			}
		}
		if sess == nil {
			_, _, hasRelay := s.selectBestRelay(node.ID)
			if directOK || hasRelay {
				s.ensureSessionAsync(node.ID)
			}
		}
	}
}

func (s *Service) pingAllPeers() {
	now := time.Now()
	ts := now.UnixNano()
	for _, peer := range s.snapshotSessions("") {
		// Keep active direct UDP NAT pinholes warm and continuously track RTT.
		if s.magic != nil {
			if addr, _, ok := s.magic.directAddrOf(peer.nodeID, now); ok {
				_, _ = s.sendDiscoPing(addr, nil)
			} else {
				s.probePeerCandidates(peer.nodeID)
			}
		}
		go func(p *peerSession) {
			_ = p.send(controlMessage{Type: ctrlPing, Timestamp: ts})
		}(peer)
	}
}

func (s *Service) sendDigestToAllPeers() {
	digest := s.opts.CRDT.Digest()
	msg := controlMessage{Type: ctrlDigest, Digest: digest}
	for _, peer := range s.snapshotSessions("") {
		go func(p *peerSession) {
			_ = p.send(msg)
		}(peer)
	}
}

func (s *Service) sendLocalTelemetryToPeer(peer *peerSession) {
	s.mu.RLock()
	tel := s.localTel
	tel.LastSeenUnix = time.Now().Unix()
	seq := s.telSeq.Add(1)
	s.mu.RUnlock()
	_ = peer.send(controlMessage{
		Type:      ctrlTelemetry,
		OriginID:  tel.NodeID,
		Seq:       seq,
		TTL:       3,
		Telemetry: &tel,
	})
}

func (s *Service) publishLocalTelemetry() {
	s.mu.RLock()
	tel := s.localTel
	tel.LastSeenUnix = time.Now().Unix()
	seq := s.telSeq.Add(1)
	s.mu.RUnlock()

	msg := controlMessage{
		Type:      ctrlTelemetry,
		OriginID:  tel.NodeID,
		Seq:       seq,
		TTL:       3,
		Telemetry: &tel,
	}
	for _, peer := range s.snapshotSessions("") {
		go func(p *peerSession) {
			_ = p.send(msg)
		}(peer)
	}
}

func (s *Service) currentCandidates() []string {
	s.netMu.RLock()
	out := append([]string(nil), s.candidates...)
	s.netMu.RUnlock()
	return out
}

// observePublicEndpoint records the reflexive address a peer saw us from. Peers
// double as STUN servers: their observations classify our NAT even when
// external STUN is unreachable (e.g. behind a Fake-IP proxy).
func (s *Service) observePublicEndpoint(peerID, endpoint string) {
	host, rawPort, err := net.SplitHostPort(strings.TrimSpace(endpoint))
	if err != nil {
		return
	}
	ip := net.ParseIP(host)
	port, err := strconv.Atoi(rawPort)
	if ip == nil || port <= 0 || !isPublicIP(ip) {
		return
	}
	s.netMu.Lock()
	if s.natInfo.PublicEndpoint == "" {
		s.natInfo.PublicEndpoint = endpoint
	}
	if peerID != "" {
		if s.observedBy == nil {
			s.observedBy = make(map[string]string)
		}
		s.observedBy[peerID] = endpoint
	}
	if !s.natInfo.STUNReachable {
		if natType := classifyObserved(s.observedBy, s.candidates, s.natInfo.UDPPort); natType != topology.MeshNATUnknown {
			s.natInfo.Type = natType
			s.natInfo.BehindNAT = natType != topology.MeshNATPublic
		}
	}
	s.observedEndpoints = mergeCandidates(s.observedEndpoints, endpoint)
	if len(s.observedEndpoints) > 8 {
		s.observedEndpoints = s.observedEndpoints[len(s.observedEndpoints)-8:]
	}
	s.candidates = mergeCandidates(s.candidates, endpoint)
	s.netMu.Unlock()
	s.updateLocalTelemetryCandidates()
}

func (s *Service) updateLocalTelemetryCandidates() {
	s.netMu.RLock()
	natInfo := s.natInfo
	candidates := append([]string(nil), s.candidates...)
	s.netMu.RUnlock()

	s.mu.Lock()
	s.localTel.MeshUDPPort = natInfo.UDPPort
	s.localTel.MeshCandidates = candidates
	s.localTel.NATType = string(natInfo.Type)
	s.localTel.PublicEndpoint = natInfo.PublicEndpoint
	s.localTel.PortMapping = natInfo.PortMapping
	s.mu.Unlock()
	s.publishLocalTelemetry()
}

func (s *Service) triggerDial() {
	select {
	case s.dialWake <- struct{}{}:
	default:
	}
}

func (s *Service) notifyStatus() {
	if s.opts.OnTelemetry != nil {
		s.opts.OnTelemetry()
	}
}

func firstString(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func cloneConnectionStats(in map[string]topology.ConnectionTraffic) map[string]topology.ConnectionTraffic {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]topology.ConnectionTraffic, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
