package transport

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"hash"
	"net"
	"sort"
	"sync"
	"time"

	"portrait/internal/topology"
)

const (
	pktDisco      byte = 0x10
	pktDirectQUIC byte = 0x20
	pktRelayQUIC  byte = 0x30

	nodeIDRawLen    = 8
	relayMACLen     = 12
	directHeaderLen = 1 + nodeIDRawLen
	relayHeaderLen  = 1 + nodeIDRawLen + nodeIDRawLen + relayMACLen

	directPathExpiry  = 15 * time.Second
	provisionalExpiry = 5 * time.Second
	relayPathExpiry   = 20 * time.Second

	// Hysteresis prevents flapping between similar-latency paths while letting
	// fast LAN paths (<2ms) immediately beat WAN paths (>20ms).
	switchMarginAbs = 15 * time.Millisecond
	switchMarginPct = 0.80
)

// peerAddr is the virtual net.Addr presented to quic.Transport. Keeping the
// remote address keyed by NodeID lets MagicConn switch underlying UDP or relay
// paths transparently without disrupting active QUIC connections or streams.
type peerAddr struct {
	nodeID string
}

func (a peerAddr) Network() string { return "portrait" }
func (a peerAddr) String() string  { return a.nodeID }

func nodeIDToBytes(id string) ([nodeIDRawLen]byte, error) {
	var out [nodeIDRawLen]byte
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != nodeIDRawLen {
		return out, errors.New("transport: invalid node id")
	}
	copy(out[:], raw)
	return out, nil
}

func bytesToNodeID(raw []byte) string {
	return hex.EncodeToString(raw[:nodeIDRawLen])
}

type incomingPacket struct {
	data []byte
	addr peerAddr
}

type peerRoute struct {
	nodeID string

	directAddr     *net.UDPAddr
	directRTT      time.Duration
	directLastSeen time.Time
	directSince    time.Time

	provisionalAddr *net.UDPAddr
	provisionalAt   time.Time

	relayID       string
	relayAddr     *net.UDPAddr
	relayLastSeen time.Time

	candidates     map[string]struct{}
	natType        topology.MeshNATType
	publicEndpoint string
	lastProbeAt    time.Time
	lastErr        string
}

type errTimeout struct{}

func (errTimeout) Error() string   { return "i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }

// magicConn multiplexes STUN, encrypted Disco probes, direct QUIC packets, and
// stateless authenticated relay packets over a single UDP socket while exposing
// a clean net.PacketConn keyed by virtual peerAddr to quic.Transport.
type magicConn struct {
	udpConn        *net.UDPConn
	selfID         string
	selfBytes      [nodeIDRawLen]byte
	relayMACKey    []byte
	ignoreLoopback bool

	onSTUN              func([]byte)
	onDisco             func([]byte, *net.UDPAddr)
	onUnverifiedDirect  func(peerID string, addr *net.UDPAddr)
	isPeerDirectBlocked func(peerID string) bool
	selectBestRelay     func(excludeID string) (relayID string, relayAddr *net.UDPAddr, ok bool)

	mu        sync.RWMutex
	routes    map[string]*peerRoute
	udpToPeer map[string]string

	readCh    chan incomingPacket
	done      chan struct{}
	closeOnce sync.Once

	macPool   sync.Pool
	framePool sync.Pool

	deadlineMu   sync.Mutex
	readDeadline time.Time
	deadlineWake chan struct{}

	readWG sync.WaitGroup
}

func newMagicConn(
	udpConn *net.UDPConn,
	selfID string,
	relayMACKey []byte,
) (*magicConn, error) {
	selfBytes, err := nodeIDToBytes(selfID)
	if err != nil {
		return nil, err
	}
	m := &magicConn{
		udpConn:        udpConn,
		selfID:         selfID,
		selfBytes:      selfBytes,
		relayMACKey:    relayMACKey,
		ignoreLoopback: !udpAddrIsLoopback(udpConn.LocalAddr()),
		routes:         make(map[string]*peerRoute),
		udpToPeer:      make(map[string]string),
		readCh:         make(chan incomingPacket, 4096),
		done:           make(chan struct{}),
		deadlineWake:   make(chan struct{}, 1),
	}
	m.macPool.New = func() any { return hmac.New(sha256.New, relayMACKey) }
	m.framePool.New = func() any { b := make([]byte, 0, 2048); return &b }
	return m, nil
}

func udpAddrIsLoopback(addr net.Addr) bool {
	udp, ok := addr.(*net.UDPAddr)
	return ok && udp.IP.IsLoopback()
}

func (m *magicConn) ignoredSource(ip net.IP) bool {
	return isIgnoredInterfaceIP(ip) || (m.ignoreLoopback && ip.IsLoopback())
}

func (m *magicConn) start() {
	m.readWG.Add(1)
	go m.readLoop()
}

func (m *magicConn) Close() error {
	var closeErr error
	m.closeOnce.Do(func() {
		close(m.done)
		closeErr = m.udpConn.Close()
	})
	m.readWG.Wait()
	return closeErr
}

func (m *magicConn) isClosed() bool {
	select {
	case <-m.done:
		return true
	default:
		return false
	}
}

func (m *magicConn) LocalAddr() net.Addr {
	return m.udpConn.LocalAddr()
}

func (m *magicConn) SetDeadline(t time.Time) error {
	return m.SetReadDeadline(t)
}

func (m *magicConn) SetReadDeadline(t time.Time) error {
	m.deadlineMu.Lock()
	m.readDeadline = t
	m.deadlineMu.Unlock()
	select {
	case m.deadlineWake <- struct{}{}:
	default:
	}
	return nil
}

func (m *magicConn) SetWriteDeadline(time.Time) error {
	return nil
}

func (m *magicConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		m.deadlineMu.Lock()
		dl := m.readDeadline
		m.deadlineMu.Unlock()

		var timer *time.Timer
		var timerCh <-chan time.Time
		if !dl.IsZero() {
			wait := time.Until(dl)
			if wait <= 0 {
				return 0, nil, errTimeout{}
			}
			timer = time.NewTimer(wait)
			timerCh = timer.C
		}

		select {
		case <-m.done:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case pkt := <-m.readCh:
			if timer != nil {
				timer.Stop()
			}
			n := copy(p, pkt.data)
			return n, pkt.addr, nil
		case <-timerCh:
			return 0, nil, errTimeout{}
		case <-m.deadlineWake:
			if timer != nil {
				timer.Stop()
			}
		}
	}
}

func (m *magicConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if m.isClosed() {
		return 0, net.ErrClosed
	}
	var peerID string
	switch v := addr.(type) {
	case peerAddr:
		peerID = v.nodeID
	case *peerAddr:
		if v != nil {
			peerID = v.nodeID
		}
	default:
		return 0, errors.New("transport: unsupported target addr")
	}
	if peerID == "" || peerID == m.selfID {
		return len(p), nil
	}

	now := time.Now()
	directBlocked := m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(peerID)
	var verifiedDirect *net.UDPAddr
	var provisionalUDP *net.UDPAddr
	var learnedRelay *net.UDPAddr

	m.mu.RLock()
	if r := m.routes[peerID]; r != nil {
		if !directBlocked {
			if r.directAddr != nil && now.Sub(r.directLastSeen) < directPathExpiry {
				verifiedDirect = cloneUDPAddr(r.directAddr)
			} else if r.provisionalAddr != nil && now.Sub(r.provisionalAt) < provisionalExpiry {
				provisionalUDP = cloneUDPAddr(r.provisionalAddr)
			}
		}
		if verifiedDirect == nil && r.relayAddr != nil && now.Sub(r.relayLastSeen) < relayPathExpiry {
			learnedRelay = cloneUDPAddr(r.relayAddr)
		}
	}
	m.mu.RUnlock()

	if verifiedDirect != nil {
		frame := make([]byte, directHeaderLen+len(p))
		frame[0] = pktDirectQUIC
		copy(frame[1:directHeaderLen], m.selfBytes[:])
		copy(frame[directHeaderLen:], p)
		_, _ = m.udpConn.WriteToUDP(frame, verifiedDirect)
		return len(p), nil
	}

	var relayUDP *net.UDPAddr
	if m.selectBestRelay != nil {
		if relayID, candidateUDP, ok := m.selectBestRelay(peerID); ok && candidateUDP != nil {
			relayUDP = candidateUDP
			m.recordOutboundRelay(peerID, relayID, candidateUDP, now)
		}
	}
	if relayUDP == nil {
		relayUDP = learnedRelay
	}
	if relayUDP == nil {
		if provisionalUDP != nil {
			frame := make([]byte, directHeaderLen+len(p))
			frame[0] = pktDirectQUIC
			copy(frame[1:directHeaderLen], m.selfBytes[:])
			copy(frame[directHeaderLen:], p)
			_, _ = m.udpConn.WriteToUDP(frame, provisionalUDP)
			return len(p), nil
		}
		// Drop silently like an unreachable UDP packet so QUIC retries smoothly
		// once a direct or relay path appears.
		return len(p), nil
	}
	dstBytes, err := nodeIDToBytes(peerID)
	if err != nil {
		return len(p), nil
	}
	bufPtr := m.framePool.Get().(*[]byte)
	need := relayHeaderLen + len(p)
	if cap(*bufPtr) < need {
		*bufPtr = make([]byte, need)
	}
	frame := (*bufPtr)[:need]
	frame[0] = pktRelayQUIC
	copy(frame[1:1+nodeIDRawLen], m.selfBytes[:])
	copy(frame[1+nodeIDRawLen:1+2*nodeIDRawLen], dstBytes[:])
	copy(frame[relayHeaderLen:], p)
	mac := m.relayMAC(frame[:1+2*nodeIDRawLen], p)
	copy(frame[1+2*nodeIDRawLen:relayHeaderLen], mac[:])
	_, _ = m.udpConn.WriteToUDP(frame, relayUDP)
	m.framePool.Put(bufPtr)
	return len(p), nil
}

func (m *magicConn) writeRaw(data []byte, dst *net.UDPAddr) error {
	if m.isClosed() {
		return net.ErrClosed
	}
	if dst == nil {
		return errors.New("transport: empty udp destination")
	}
	_, err := m.udpConn.WriteToUDP(data, dst)
	return err
}

func (m *magicConn) readLoop() {
	defer m.readWG.Done()
	buf := make([]byte, 4096)
	for {
		n, src, err := m.udpConn.ReadFromUDP(buf)
		if err != nil {
			if m.isClosed() {
				return
			}
			continue
		}
		if n == 0 || src == nil {
			continue
		}
		kind := buf[0]
		switch {
		case kind == 0x00 || kind == 0x01:
			if m.onSTUN != nil {
				pkt := append([]byte(nil), buf[:n]...)
				m.onSTUN(pkt)
			}
		case kind == pktDisco:
			if m.onDisco != nil {
				pkt := append([]byte(nil), buf[:n]...)
				m.onDisco(pkt, cloneUDPAddr(src))
			}
		case kind == pktDirectQUIC:
			m.handleDirectQUIC(buf[:n], src)
		case kind == pktRelayQUIC:
			m.handleRelayQUIC(buf[:n], src)
		}
	}
}

func (m *magicConn) handleDirectQUIC(raw []byte, src *net.UDPAddr) {
	if len(raw) <= directHeaderLen {
		return
	}
	srcID := bytesToNodeID(raw[1:directHeaderLen])
	if srcID == "" || srcID == m.selfID {
		return
	}
	if m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(srcID) {
		return
	}

	now := time.Now()
	needProbe := false
	ignoredSrc := m.ignoredSource(src.IP)
	m.mu.Lock()
	r := m.routeLocked(srcID)
	switch {
	case r.directAddr != nil && udpAddrEqual(r.directAddr, src):
		r.directLastSeen = now
	case !ignoredSrc && (r.directAddr == nil || now.Sub(r.directLastSeen) >= directPathExpiry):
		r.provisionalAddr = cloneUDPAddr(src)
		r.provisionalAt = now
		needProbe = true
	case !ignoredSrc:
		// Do not blindly overwrite a verified direct address from an
		// unauthenticated header; trigger an AEAD Disco probe to confirm roam.
		needProbe = true
	}
	m.mu.Unlock()

	if needProbe && m.onUnverifiedDirect != nil {
		m.onUnverifiedDirect(srcID, cloneUDPAddr(src))
	}
	m.deliverQUIC(srcID, raw[directHeaderLen:])
}

func (m *magicConn) handleRelayQUIC(raw []byte, src *net.UDPAddr) {
	if len(raw) <= relayHeaderLen {
		return
	}
	srcID := bytesToNodeID(raw[1 : 1+nodeIDRawLen])
	dstID := bytesToNodeID(raw[1+nodeIDRawLen : 1+2*nodeIDRawLen])
	if srcID == "" || dstID == "" || srcID == dstID || srcID == m.selfID {
		return
	}
	payload := raw[relayHeaderLen:]
	expectedMAC := m.relayMAC(raw[:1+2*nodeIDRawLen], payload)
	if subtle.ConstantTimeCompare(raw[1+2*nodeIDRawLen:relayHeaderLen], expectedMAC[:]) != 1 {
		return
	}

	if dstID == m.selfID {
		now := time.Now()
		m.mu.Lock()
		relayPeerID := m.udpToPeer[src.String()]
		r := m.routeLocked(srcID)
		r.relayID = relayPeerID
		r.relayAddr = cloneUDPAddr(src)
		r.relayLastSeen = now
		m.mu.Unlock()

		m.deliverQUIC(srcID, payload)
		return
	}

	// Stateless 1-hop relay: forward only to a peer with a live direct UDP
	// address on this node, preventing reflection attacks and routing loops.
	now := time.Now()
	var forwardTo *net.UDPAddr
	m.mu.RLock()
	if r := m.routes[dstID]; r != nil {
		if r.directAddr != nil && now.Sub(r.directLastSeen) < directPathExpiry {
			forwardTo = cloneUDPAddr(r.directAddr)
		} else if r.provisionalAddr != nil && now.Sub(r.provisionalAt) < provisionalExpiry {
			forwardTo = cloneUDPAddr(r.provisionalAddr)
		}
	}
	m.mu.RUnlock()
	if forwardTo == nil {
		return
	}
	_, _ = m.udpConn.WriteToUDP(raw, forwardTo)
}

func (m *magicConn) deliverQUIC(peerID string, payload []byte) {
	pkt := incomingPacket{
		data: append([]byte(nil), payload...),
		addr: peerAddr{nodeID: peerID},
	}
	select {
	case m.readCh <- pkt:
	default:
		// Drop on backpressure rather than stalling the socket reader.
	}
}

func (m *magicConn) routeLocked(peerID string) *peerRoute {
	r, ok := m.routes[peerID]
	if !ok {
		r = &peerRoute{
			nodeID:     peerID,
			candidates: make(map[string]struct{}),
		}
		m.routes[peerID] = r
	}
	return r
}

// recordVerifiedDirect updates a peer's verified direct UDP path after an
// AEAD-authenticated Disco exchange, applying RTT hysteresis to prevent flaps.
func (m *magicConn) recordVerifiedDirect(peerID string, addr *net.UDPAddr, rtt time.Duration, fromPong bool) {
	if peerID == "" || peerID == m.selfID || addr == nil {
		return
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	r := m.routeLocked(peerID)
	addrCopy := cloneUDPAddr(addr)
	r.candidates[addrCopy.String()] = struct{}{}
	m.udpToPeer[addrCopy.String()] = peerID

	currentLive := r.directAddr != nil && now.Sub(r.directLastSeen) < directPathExpiry
	if !currentLive {
		r.directAddr = addrCopy
		r.directLastSeen = now
		r.directSince = now
		if rtt > 0 {
			r.directRTT = rtt
		}
		r.lastErr = ""
		return
	}
	if udpAddrEqual(r.directAddr, addrCopy) {
		r.directLastSeen = now
		if rtt > 0 {
			if r.directRTT == 0 {
				r.directRTT = rtt
			} else {
				r.directRTT = (r.directRTT*3 + rtt) / 4
			}
		}
		return
	}
	// Only switch to a different live address on measured Pong RTT improvement
	// exceeding the hysteresis margin.
	if fromPong && rtt > 0 && (r.directRTT == 0 || isSignificantlyFaster(rtt, r.directRTT)) {
		r.directAddr = addrCopy
		r.directRTT = rtt
		r.directLastSeen = now
		r.directSince = now
		r.lastErr = ""
	}
}

func isSignificantlyFaster(candidate, current time.Duration) bool {
	if candidate <= 0 {
		return false
	}
	if current <= 0 {
		return true
	}
	pctThreshold := time.Duration(float64(current) * switchMarginPct)
	return candidate+switchMarginAbs < current && candidate < pctThreshold
}

func (m *magicConn) recordOutboundRelay(peerID, relayID string, relayAddr *net.UDPAddr, now time.Time) {
	m.mu.Lock()
	r := m.routeLocked(peerID)
	r.relayID = relayID
	r.relayAddr = cloneUDPAddr(relayAddr)
	r.relayLastSeen = now
	m.mu.Unlock()
}

func (m *magicConn) touchVerifiedDirect(peerID string, addr *net.UDPAddr, now time.Time) bool {
	if peerID == "" || addr == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routes[peerID]
	if r == nil || r.directAddr == nil || now.Sub(r.directLastSeen) >= directPathExpiry {
		return false
	}
	if !udpAddrEqual(r.directAddr, addr) {
		return false
	}
	r.directLastSeen = now
	return true
}

func (m *magicConn) directAddrOf(peerID string, now time.Time) (*net.UDPAddr, time.Duration, bool) {
	if m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(peerID) {
		return nil, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.routes[peerID]
	if r == nil || r.directAddr == nil || now.Sub(r.directLastSeen) >= directPathExpiry {
		return nil, 0, false
	}
	return cloneUDPAddr(r.directAddr), r.directRTT, true
}

func (m *magicConn) peerByUDPAddr(addr string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.udpToPeer[addr]
}

func (m *magicConn) mergeCandidates(peerID string, addrs []string) {
	if peerID == "" || peerID == m.selfID || len(addrs) == 0 {
		return
	}
	m.mu.Lock()
	r := m.routeLocked(peerID)
	for _, addr := range addrs {
		if addr != "" {
			r.candidates[addr] = struct{}{}
		}
	}
	m.mu.Unlock()
}

func (m *magicConn) candidatesOf(peerID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.routes[peerID]
	if r == nil || len(r.candidates) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.candidates))
	for addr := range r.candidates {
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

func (m *magicConn) setNATMeta(peerID string, natType, publicEndpoint string) {
	if peerID == "" || peerID == m.selfID {
		return
	}
	m.mu.Lock()
	r := m.routeLocked(peerID)
	if natType != "" {
		r.natType = topology.MeshNATType(natType)
	}
	if publicEndpoint != "" {
		r.publicEndpoint = publicEndpoint
	}
	m.mu.Unlock()
}

func (m *magicConn) markProbed(peerID string, now time.Time) {
	m.mu.Lock()
	r := m.routeLocked(peerID)
	r.lastProbeAt = now
	m.mu.Unlock()
}

// resetDirectForRoam shortens remaining direct-path lease to 2s after an OS
// network change: healthy paths renew immediately via Disco Pong while broken
// paths fall back to relay well before QUIC idles out.
func (m *magicConn) resetDirectForRoam() {
	cutoff := time.Now().Add(-(directPathExpiry - 2*time.Second))
	m.mu.Lock()
	for _, r := range m.routes {
		if r.directLastSeen.After(cutoff) {
			r.directLastSeen = cutoff
		}
	}
	m.mu.Unlock()
}

// invalidateDirect immediately clears a peer's direct address (used when direct
// path probing is blocked or reset).
func (m *magicConn) invalidateDirect(peerID string) {
	m.mu.Lock()
	if r := m.routes[peerID]; r != nil {
		r.directAddr = nil
		r.directLastSeen = time.Time{}
		r.provisionalAddr = nil
		r.provisionalAt = time.Time{}
	}
	m.mu.Unlock()
}

// setSessionError records why the last session attempt to peerID failed so the
// UI can explain a peer that has a path but no session.
func (m *magicConn) setSessionError(peerID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.routes[peerID]; r != nil {
		if err == nil {
			r.lastErr = ""
		} else {
			r.lastErr = err.Error()
		}
	}
}

func (m *magicConn) peerStatus(peerID string, sessionOpen bool, sessionRTTMs int64, now time.Time) topology.MeshPeerStatus {
	directBlocked := m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(peerID)
	m.mu.RLock()
	r := m.routes[peerID]
	if r == nil {
		m.mu.RUnlock()
		status := topology.MeshPeerStatus{NodeID: peerID, Mode: topology.MeshPathOffline}
		if sessionOpen {
			status.Mode = topology.MeshPathConnecting
		}
		return status
	}
	status := topology.MeshPeerStatus{
		NodeID:         peerID,
		CandidateCount: len(r.candidates),
		NATType:        r.natType,
		PublicEndpoint: r.publicEndpoint,
		Error:          r.lastErr,
	}
	directActive := !directBlocked && r.directAddr != nil && now.Sub(r.directLastSeen) < directPathExpiry
	relayActive := r.relayAddr != nil && now.Sub(r.relayLastSeen) < relayPathExpiry
	if directActive {
		status.Mode = topology.MeshPathDirect
		status.Transport = "quic"
		status.Address = r.directAddr.String()
		status.LastSeenUnix = r.directLastSeen.Unix()
		if !r.directSince.IsZero() {
			status.DirectSinceUnix = r.directSince.Unix()
		}
		if r.directRTT > 0 {
			status.RTTMs = r.directRTT.Milliseconds()
			if status.RTTMs == 0 {
				status.RTTMs = 1
			}
		} else if sessionRTTMs > 0 {
			status.RTTMs = sessionRTTMs
		}
	} else if sessionOpen || relayActive {
		status.Mode = topology.MeshPathRelayed
		status.Transport = "relay"
		status.RelayNodeID = r.relayID
		if !r.relayLastSeen.IsZero() {
			status.LastSeenUnix = r.relayLastSeen.Unix()
		}
		if sessionRTTMs > 0 {
			status.RTTMs = sessionRTTMs
		}
	} else if len(r.candidates) > 0 && now.Sub(r.lastProbeAt) < 15*time.Second {
		status.Mode = topology.MeshPathPunching
	} else {
		status.Mode = topology.MeshPathOffline
	}
	m.mu.RUnlock()
	return status
}

func (m *magicConn) relayMAC(header, payload []byte) [relayMACLen]byte {
	mac := m.macPool.Get().(hash.Hash)
	mac.Reset()
	_, _ = mac.Write(header)
	_, _ = mac.Write(payload)
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	m.macPool.Put(mac)
	var out [relayMACLen]byte
	copy(out[:], sum[:relayMACLen])
	return out
}

func computeRelayMAC(key, header, payload []byte) [relayMACLen]byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(header)
	_, _ = mac.Write(payload)
	sum := mac.Sum(nil)
	var out [relayMACLen]byte
	copy(out[:], sum[:relayMACLen])
	return out
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	ip := make(net.IP, len(addr.IP))
	copy(ip, addr.IP)
	return &net.UDPAddr{IP: ip, Port: addr.Port, Zone: addr.Zone}
}

func udpAddrEqual(a, b *net.UDPAddr) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Port == b.Port && a.Zone == b.Zone && a.IP.Equal(b.IP)
}
