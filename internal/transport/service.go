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

// Options configures Portrait's dual-protocol mesh transport Service.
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

// Service multiplexes authenticated TCP and QUIC sessions on one mesh port.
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

	tcpListener   net.Listener
	magic         *magicConn
	quicTransport *quic.Transport
	quicListener  *quic.Listener

	mu          sync.RWMutex
	peers       map[sessionKey]*peerSession
	dialing     map[sessionKey]*dialAttempt
	retryAt     map[sessionKey]time.Time
	seeding     map[string]bool
	seedOwners  map[string]string
	seeds       []string
	telemetry   map[string]topology.NodeTelemetry
	seenTelSeq  map[string]uint64
	localTel    topology.NodeTelemetry
	telSeq      atomic.Uint64
	blockDirect map[string]bool

	flows        map[flowKey]*flow
	dataAcceptCh chan inboundDataStream
	statusWake   chan struct{}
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
	serverTLS.NextProtos = []string{flowALPN, meshALPN}
	clientTLS.NextProtos = []string{flowALPN, meshALPN}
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
		peers:          make(map[sessionKey]*peerSession),
		dialing:        make(map[sessionKey]*dialAttempt),
		retryAt:        make(map[sessionKey]time.Time),
		seeding:        make(map[string]bool),
		seedOwners:     make(map[string]string),
		seeds:          seeds,
		telemetry:      make(map[string]topology.NodeTelemetry),
		seenTelSeq:     make(map[string]uint64),
		blockDirect:    make(map[string]bool),
		flows:          make(map[flowKey]*flow),
		dataAcceptCh:   make(chan inboundDataStream, 128),
		statusWake:     make(chan struct{}, 1),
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

// Start reserves both sockets before launching discovery and session workers.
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
	udpConn, tcpListener, err := ListenMesh(udpAddr)
	if err != nil {
		cancel()
		return err
	}
	s.tcpListener = tcpListener
	_ = udpConn.SetReadBuffer(8 << 20)
	_ = udpConn.SetWriteBuffer(8 << 20)
	bound := udpConn.LocalAddr().(*net.UDPAddr)
	s.listenAddr = bound.String()
	s.udpConn = udpConn

	magic, err := newMagicConn(udpConn, s.opts.Identity.NodeID, s.relayMACKey)
	if err != nil {
		_ = tcpListener.Close()
		_ = udpConn.Close()
		cancel()
		return err
	}
	magic.onSTUN = s.handleSTUNPacket
	magic.onDisco = s.handleDiscoPacket
	magic.onUnverifiedDirect = s.maybeReverseProbe
	magic.isPeerDirectBlocked = s.isPeerDirectBlocked
	magic.selectBestRelay = s.selectBestRelay
	magic.onRelayMiss = s.reportRelayMiss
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
	s.quicTransport = qt
	ln, err := qt.Listen(s.serverTLS, defaultQUICConfig())
	if err != nil {
		s.stopRoamMonitor()
		_ = tcpListener.Close()
		_ = magic.Close()
		_ = qt.Close()
		cancel()
		return fmt.Errorf("transport: listen quic: %w", err)
	}
	s.quicListener = ln

	s.wg.Add(1)
	go s.acceptQUICLoop(ctx, ln)
	s.wg.Add(1)
	go s.acceptTCPLoop(ctx, tcpListener)
	s.wg.Add(1)
	go s.maintenanceLoop(ctx)
	s.wg.Add(1)
	go s.maintainFlows(ctx)
	if s.opts.OnTelemetry != nil {
		s.wg.Go(func() { s.statusLoop(ctx) })
	}
	s.wg.Add(1)
	go s.natLoop(ctx)
	s.wg.Add(1)
	go s.mappingLoop(ctx)
	return nil
}

// ListenAddr returns the shared TCP/UDP address (host:port).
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

	if s.tcpListener != nil {
		_ = s.tcpListener.Close()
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

// ConnectedPeers implements overlay.StreamTransport.
func (s *Service) ConnectedPeers() []string {
	sessions := s.snapshotSessions("")
	out := make([]string, 0, len(sessions))
	for _, p := range sessions {
		out = append(out, p.nodeID)
	}
	sort.Strings(out)
	return out
}

// AddSeeds registers additional bootstrap addresses.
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
	s.broadcastControl(msg, excludeNodeID)
}

func (s *Service) broadcastControl(msg controlMessage, excludeID string) {
	peers := s.snapshotSessions(excludeID)
	if len(peers) == 0 {
		return
	}
	frame, err := encodeControl(msg)
	if err != nil {
		return
	}
	for _, p := range peers {
		if p.nodeID == msg.OriginID {
			continue
		}
		go p.sendFrame(frame)
	}
}

// UpdateLocalTelemetry records local dataplane status and gossips telemetry.
func (s *Service) UpdateLocalTelemetry(status DataplaneStatus) {
	s.netMu.RLock()
	natInfo := s.natInfo
	candidates := append([]string(nil), s.candidates...)
	s.netMu.RUnlock()

	sessions := s.snapshotSessions("")
	rttMap := make(map[string]int64, len(sessions))
	pathMap := make(map[string]topology.PeerPath, len(sessions))
	now := time.Now()
	for _, p := range sessions {
		st := s.sessionStatus(p, now)
		rttMap[p.nodeID] = max(1, st.RTTMs)
		pathMap[p.nodeID] = topology.PeerPath{Mode: st.Mode, RelayNodeID: st.RelayNodeID, Transport: st.Transport}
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
		MeshTCPEndpoint:  natInfo.TCPEndpoint,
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
		copyTel.Online = (now - tel.LastSeenUnix) <= 25
		out[id] = copyTel
	}
	for _, peer := range s.peers {
		id := peer.nodeID
		if !peer.healthy() {
			continue
		}
		tel, exists := out[id]
		if !exists || !tel.Online {
			// A heartbeat establishes presence, but cannot refresh stale paths
			// or services from a previous process.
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
	for _, node := range s.opts.CRDT.Nodes() {
		if node.ID != s.opts.Identity.NodeID {
			peerIDs[node.ID] = struct{}{}
		}
	}
	for _, sess := range s.snapshotSessions("") {
		status.Peers[sess.nodeID] = s.sessionStatus(sess, now)
		delete(peerIDs, sess.nodeID)
	}
	for id := range peerIDs {
		st := topology.MeshPeerStatus{NodeID: id, Mode: topology.MeshPathOffline}
		if s.magic != nil {
			st = s.magic.peerStatus(id, false, 0, now)
		}
		if st.Mode == topology.MeshPathDirect || st.Mode == topology.MeshPathRelayed {
			st.Mode = topology.MeshPathConnecting
			st.Transport = ""
		}
		status.Peers[id] = st
	}
	return status
}

func (s *Service) sessionStatus(p *peerSession, now time.Time) topology.MeshPeerStatus {
	st := s.magic.peerStatus(p.nodeID, true, p.rttMs.Load(), now)
	st.Error = ""
	if p.protocol == topology.MeshTCP {
		st.Mode = topology.MeshPathDirect
		st.Transport = "tcp"
		st.Address = p.conn.RemoteAddr().String()
		st.RelayNodeID = ""
		st.RTTMs = p.rttMs.Load()
		st.DirectSinceUnix = p.since.Unix()
		st.LastSeenUnix = time.Unix(0, p.lastPong.Load()).Unix()
	}
	return st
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
	s.natInfo.TCPEndpoint = ""
	s.observedEndpoints = nil
	s.observedBy = nil
	s.netMu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// Repair existing routes immediately, even if STUN is slow or blocked.
		s.reconcilePeers()
		s.pingAllPeers()
		s.refreshNAT(ctx)
		for _, peer := range s.snapshotSessions("") {
			s.sendCallMeMaybe(peer.nodeID)
		}
		s.notifyStatus()
		if !s.udpConn.LocalAddr().(*net.UDPAddr).IP.IsLoopback() {
			s.tryPortMapping(ctx)
		}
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
		s.magic.forgetRelay(peerID)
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
		tel.Online = true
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
			s.broadcastControl(fwd, peer.nodeID)
		}
		s.notifyStatus()
		if s.liveSession(msg.OriginID) == nil {
			s.triggerDial()
		}

	case ctrlRelayUnavailable:
		s.magic.rejectRelay(msg.TargetID, peer.nodeID, time.Now())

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
		// Multiple pongs can arrive together after a partition. Only sample
		// probes sent after the preceding reply, and reset the old estimate
		// on recovery so queued replies cannot dominate the new path's RTT.
		now := time.Now()
		last := peer.lastPong.Load()
		if msg.Timestamp < last || msg.Timestamp > now.UnixNano() {
			return
		}
		recovered := now.Sub(time.Unix(0, last)) >= peer.timeout()
		if mux, ok := peer.conn.(quicMux); ok {
			stats := mux.ConnectionStats()
			peer.pacer.sample(now, stats.BytesSent, stats.SmoothedRTT, recovered)
			peer.updateCounters(now, stats.PacketsSent, stats.PacketsLost, recovered)
		} else if peer.tcp != nil {
			if stats, ok := tcpCounters(peer.tcp); ok {
				peer.updateCounters(now, stats.sent, stats.retrans, recovered)
				peer.pacer.sample(now, stats.bytes, stats.rtt, recovered)
			}
		}
		peer.lastPong.Store(now.UnixNano())
		if recovered {
			peer.rttMs.Store(0)
			go func() { _ = peer.send(controlMessage{Type: ctrlPing, Timestamp: time.Now().UnixNano()}) }()
		} else {
			peer.observeRTT(max(1, now.Sub(time.Unix(0, msg.Timestamp)).Milliseconds()))
		}
		if peer.needsAlternative() {
			s.prepareAlternative(peer, now)
		}
		s.notifyStatus()
	}
}

func (s *Service) maintenanceLoop(ctx context.Context) {
	defer s.wg.Done()
	reconcileTicker := time.NewTicker(1500 * time.Millisecond)
	pingTicker := time.NewTicker(pingInterval)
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

	s.mu.RLock()
	seeds := append([]string(nil), s.seeds...)
	s.mu.RUnlock()
	for _, seed := range seeds {
		s.reconcileSeed(seed)
	}

	for _, node := range s.opts.CRDT.Nodes() {
		if node.ID == s.opts.Identity.NodeID {
			continue
		}
		s.magic.mergeCandidates(node.ID, node.MeshDialAddrs())

		_, _, directOK := s.magic.directAddrOf(node.ID, now)
		udpKey := sessionKey{node.ID, topology.MeshUDP}
		tcpKey := sessionKey{node.ID, topology.MeshTCP}
		udp, tcp := s.sessionFor(udpKey), s.sessionFor(tcpKey)
		pref := s.preference(node.ID)
		if !directOK && tcp.needsAlternative() {
			s.probePeerCandidates(node.ID)
			if udp != nil {
				s.sendCallMeMaybe(node.ID)
			}
		}
		if udp == nil && (pref != topology.MeshTCP || tcp.needsAlternative()) {
			if directOK || s.selectBestRelay(node.ID) != nil {
				s.startDial(udpKey, true)
			}
		}
		if tcp == nil && s.shouldProbeTCP(node.ID) && len(s.tcpCandidates(node.ID)) > 0 {
			s.startDial(tcpKey, true)
		}
	}
}

func (s *Service) pingAllPeers() {
	now := time.Now()
	s.mu.RLock()
	sessions := make([]*peerSession, 0, len(s.peers))
	for _, peer := range s.peers {
		sessions = append(sessions, peer)
	}
	s.mu.RUnlock()
	for _, peer := range sessions {
		if now.Sub(time.Unix(0, peer.lastPong.Load())) > sessionExpiry {
			peer.close()
			continue
		}
		// Start the alternate handshake while the current session can still
		// carry existing traffic. Periodic reconciliation handles retries.
		if peer.needsAlternative() {
			if peer.protocol == topology.MeshUDP && peer.stalled(now) {
				s.repairUDP(peer, now)
			}
			s.prepareAlternative(peer, now)
		}
		// Keep active direct UDP NAT pinholes warm and continuously track RTT.
		if peer.protocol == topology.MeshUDP || s.sessionFor(sessionKey{peer.nodeID, topology.MeshUDP}) == nil {
			if addr, _, ok := s.magic.directAddrOf(peer.nodeID, now); ok {
				_ = s.sendDiscoPing(addr, nil)
			} else {
				s.probePeerCandidates(peer.nodeID)
			}
		}
		go func(p *peerSession) {
			_ = p.send(controlMessage{Type: ctrlPing, Timestamp: time.Now().UnixNano()})
		}(peer)
	}
}

func (s *Service) sendDigestToAllPeers() {
	digest := s.opts.CRDT.Digest()
	msg := controlMessage{Type: ctrlDigest, Digest: digest}
	s.broadcastControl(msg, "")
}

func (s *Service) localTelemetryMessage() controlMessage {
	s.mu.RLock()
	tel := s.localTel
	tel.LastSeenUnix = time.Now().Unix()
	seq := s.telSeq.Add(1)
	s.mu.RUnlock()

	return controlMessage{
		Type:      ctrlTelemetry,
		OriginID:  tel.NodeID,
		Seq:       seq,
		TTL:       3,
		Telemetry: &tel,
	}
}

func (s *Service) publishLocalTelemetry() {
	s.broadcastControl(s.localTelemetryMessage(), "")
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
	if s.observedBy[peerID] == endpoint {
		s.netMu.Unlock()
		return
	}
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
	s.localTel.MeshTCPEndpoint = natInfo.TCPEndpoint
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
	if s.opts.OnTelemetry == nil {
		return
	}
	select {
	case s.statusWake <- struct{}{}:
	default:
	}
}

// Keep topology snapshots and UI serialization off the socket reader.
func (s *Service) statusLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.statusWake:
		}
		s.opts.OnTelemetry()
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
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
