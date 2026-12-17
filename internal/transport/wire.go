package transport

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"hash"
	"net"
	"net/netip"
	"sort"
	"sync"
	"syscall"
	"time"

	"golang.org/x/time/rate"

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
	if len(id) != hex.EncodedLen(len(out)) {
		return out, errors.New("transport: invalid node id")
	}
	_, err := hex.Decode(out[:], []byte(id))
	return out, err
}

func bytesToNodeID(raw []byte) string {
	return hex.EncodeToString(raw[:nodeIDRawLen])
}

type peerRoute struct {
	peerAddr

	directAddr        *net.UDPAddr
	directRTT         time.Duration
	directLastSeen    time.Time
	directSince       time.Time
	directVerified    bool
	directPausedUntil time.Time

	provisionalAddr *net.UDPAddr
	provisionalAt   time.Time

	relayID         string
	relayAddr       *net.UDPAddr
	relayLastSeen   time.Time
	relaySelected   time.Time
	relayRedundancy bool
	relaySince      time.Time
	learnedRelay    *net.UDPAddr
	relayFailures   map[string]relayFailure
	lastRepair      time.Time

	candidates     map[string]struct{}
	natType        topology.MeshNATType
	publicEndpoint string
	lastProbeAt    time.Time
	lastErr        string
}

// magicConn multiplexes STUN, encrypted Disco probes, direct QUIC packets, and
// stateless authenticated relay packets over a single UDP socket while exposing
// a clean net.PacketConn keyed by virtual peerAddr to quic.Transport.
type magicConn struct {
	udpConn        *net.UDPConn
	selfID         string
	selfBytes      [nodeIDRawLen]byte
	ignoreLoopback bool

	onSTUN              func([]byte)
	onDisco             func([]byte, *net.UDPAddr)
	onUnverifiedDirect  func(peerID string, addr *net.UDPAddr)
	isPeerDirectBlocked func(peerID string) bool
	selectBestRelay     func(target string) *net.UDPAddr
	onRelayMiss         func(sender, target string)

	mu        sync.RWMutex
	routes    map[string]*peerRoute
	udpToPeer map[netip.AddrPort]string
	byID      map[[nodeIDRawLen]byte]*peerRoute

	done      chan struct{}
	closeOnce sync.Once

	macPool    sync.Pool
	framePool  sync.Pool
	copyBudget *rate.Limiter
	missBudget *rate.Limiter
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
		copyBudget:     rate.NewLimiter(192<<10, 32<<10),
		missBudget:     rate.NewLimiter(8, 4),
		selfID:         selfID,
		selfBytes:      selfBytes,
		ignoreLoopback: !udpAddrIsLoopback(udpConn.LocalAddr()),
		routes:         make(map[string]*peerRoute),
		udpToPeer:      make(map[netip.AddrPort]string),
		byID:           make(map[[nodeIDRawLen]byte]*peerRoute),
		done:           make(chan struct{}),
	}
	m.macPool.New = func() any { return hmac.New(sha256.New, relayMACKey) }
	m.framePool.New = func() any { b := make([]byte, 0, 4096); return &b }
	return m, nil
}

func udpAddrIsLoopback(addr net.Addr) bool {
	udp, ok := addr.(*net.UDPAddr)
	return ok && udp.IP.IsLoopback()
}

func (m *magicConn) ignoredSource(ip net.IP) bool {
	return isIgnoredInterfaceIP(ip) || (m.ignoreLoopback && ip.IsLoopback())
}

func (m *magicConn) Close() error {
	var closeErr error
	m.closeOnce.Do(func() {
		close(m.done)
		closeErr = m.udpConn.Close()
	})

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

func (m *magicConn) SetDeadline(t time.Time) error      { return m.udpConn.SetDeadline(t) }
func (m *magicConn) SetReadDeadline(t time.Time) error  { return m.udpConn.SetReadDeadline(t) }
func (m *magicConn) SetWriteDeadline(t time.Time) error { return m.udpConn.SetWriteDeadline(t) }
func (m *magicConn) SetReadBuffer(n int) error          { return m.udpConn.SetReadBuffer(n) }
func (m *magicConn) SetWriteBuffer(n int) error         { return m.udpConn.SetWriteBuffer(n) }

func (m *magicConn) writeDirect(p []byte, addr *net.UDPAddr) {
	buf := m.framePool.Get().(*[]byte)
	size := directHeaderLen + len(p)
	if cap(*buf) < size {
		*buf = make([]byte, size)
	}
	frame := (*buf)[:size]
	frame[0] = pktDirectQUIC
	copy(frame[1:directHeaderLen], m.selfBytes[:])
	copy(frame[directHeaderLen:], p)
	_, _ = m.udpConn.WriteToUDP(frame, addr)
	m.framePool.Put(buf)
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
	var learnedRelay, relayUDP *net.UDPAddr
	var redundant bool

	m.mu.RLock()
	if r := m.routes[peerID]; r != nil {
		if !directBlocked {
			if r.directLive(now) {
				verifiedDirect = r.directAddr
			} else if !now.Before(r.directPausedUntil) && now.Sub(r.provisionalAt) < provisionalExpiry {
				provisionalUDP = r.provisionalAddr
			}
		}
		if verifiedDirect == nil {
			if now.Sub(r.relaySelected) < time.Second {
				relayUDP = r.relayAddr
				redundant = r.relayRedundancy
			}
			if now.Sub(r.relayLastSeen) < relayPathExpiry {
				learnedRelay = r.learnedRelay
			}
		}
	}
	m.mu.RUnlock()

	if verifiedDirect != nil {
		m.writeDirect(p, verifiedDirect)
		return len(p), nil
	}

	if relayUDP == nil && m.selectBestRelay != nil {
		relayUDP = m.selectBestRelay(peerID)
	}
	if relayUDP == nil {
		relayUDP = learnedRelay
	}
	if relayUDP == nil {
		if provisionalUDP != nil {
			m.writeDirect(p, provisionalUDP)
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
	// QUIC deduplicates identical packets. Bound recovery traffic across
	// all destinations and never queue an extra copy behind new traffic.
	const copies = 2
	if redundant && m.copyBudget.AllowN(now, copies*len(frame)) {
		for range copies {
			_, _ = m.udpConn.WriteToUDP(frame, relayUDP)
		}
	}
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

// Read directly on QUIC's packet reader. The scratch frame also covers
// the envelope and larger discovery packets, independent of len(p).
func (m *magicConn) ReadFrom(p []byte) (int, net.Addr, error) {
	scratch := m.framePool.Get().(*[]byte)
	defer m.framePool.Put(scratch)
	buf := (*scratch)[:4096]
	for {
		n, addr, err := m.udpConn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
				continue
			}
			return 0, nil, err
		}
		if n == 0 {
			continue
		}
		switch buf[0] {
		case 0, 1:
			if m.onSTUN != nil {
				m.onSTUN(buf[:n])
			}
		case pktDisco:
			if m.onDisco != nil {
				m.onDisco(buf[:n], net.UDPAddrFromAddrPort(addr))
			}
		case pktDirectQUIC:
			if peer := m.verifiedSource(buf[:n], addr); peer != nil {
				return copy(p, buf[directHeaderLen:n]), peer, nil
			}
			if id := m.handleDirectQUIC(buf[:n], net.UDPAddrFromAddrPort(addr)); id != "" {
				return copy(p, buf[directHeaderLen:n]), peerAddr{id}, nil
			}
		case pktRelayQUIC:
			if peer := m.handleRelayQUIC(buf[:n], addr); peer != nil {
				return copy(p, buf[relayHeaderLen:n]), peer, nil
			}
		}
	}
}

// Reuse the immutable virtual address for verified packets. New or roaming
// endpoints still go through the discovery and provisional-route checks.
func (m *magicConn) verifiedSource(packet []byte, src netip.AddrPort) *peerAddr {
	if len(packet) <= directHeaderLen {
		return nil
	}
	id := [nodeIDRawLen]byte(packet[1:directHeaderLen])
	m.mu.RLock()
	r := m.byID[id]
	now := time.Now()
	if !r.directFresh(now) || !r.directVerified || r.directAddr.AddrPort() != src {
		m.mu.RUnlock()
		return nil
	}
	refresh := now.Sub(r.directLastSeen) > time.Second
	m.mu.RUnlock()
	if m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(r.nodeID) {
		return nil
	}
	if refresh {
		m.mu.Lock()
		if r.directVerified && r.directAddr != nil && r.directAddr.AddrPort() == src {
			r.directLastSeen = time.Now()
		}
		m.mu.Unlock()
	}
	return &r.peerAddr
}

func (m *magicConn) handleDirectQUIC(raw []byte, src *net.UDPAddr) string {
	if len(raw) <= directHeaderLen {
		return ""
	}
	srcID := bytesToNodeID(raw[1:directHeaderLen])
	if srcID == "" || srcID == m.selfID {
		return ""
	}
	if m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(srcID) {
		return ""
	}

	now := time.Now()
	needProbe := false
	ignoredSrc := m.ignoredSource(src.IP)
	m.mu.Lock()
	r := m.routeLocked(srcID)
	fresh := r.directFresh(now)
	switch {
	case fresh && r.directVerified && udpAddrEqual(r.directAddr, src):
		r.directLastSeen = now
	case !ignoredSrc && !fresh:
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
	return srcID
}

func (m *magicConn) handleRelayQUIC(raw []byte, src netip.AddrPort) *peerAddr {
	if len(raw) <= relayHeaderLen {
		return nil
	}
	from := [nodeIDRawLen]byte(raw[1:])
	to := [nodeIDRawLen]byte(raw[1+nodeIDRawLen:])
	if from == to || from == m.selfBytes {
		return nil
	}
	payload := raw[relayHeaderLen:]
	expected := m.relayMAC(raw[:1+2*nodeIDRawLen], payload)
	if subtle.ConstantTimeCompare(raw[1+2*nodeIDRawLen:relayHeaderLen], expected[:]) != 1 {
		return nil
	}
	now := time.Now()
	if to == m.selfBytes {
		// The relay used on the reverse path need not be the best outbound
		// relay. Remember it only for bootstrap while no session is available.
		m.mu.Lock()
		r := m.byID[from]
		if r == nil {
			r = m.routeLocked(bytesToNodeID(from[:]))
		}
		if r.learnedRelay == nil || r.learnedRelay.AddrPort() != src {
			r.learnedRelay = net.UDPAddrFromAddrPort(src)
		}
		r.relayLastSeen = now
		m.mu.Unlock()
		return &r.peerAddr
	}
	// Forward exactly one hop, using only an existing direct route. Route
	// addresses are immutable and replaced atomically under m.mu.
	var dst *net.UDPAddr
	var sender string
	m.mu.RLock()
	if r := m.byID[to]; r != nil {
		if r.directReachable(now) {
			dst = r.directAddr
		} else if !now.Before(r.directPausedUntil) && r.provisionalAddr != nil && now.Sub(r.provisionalAt) < provisionalExpiry {
			dst = r.provisionalAddr
		}
	}
	if dst == nil && m.onRelayMiss != nil {
		if r := m.byID[from]; r.directReachable(now) && r.directAddr.AddrPort() == src {
			sender = r.nodeID
		}
	}
	m.mu.RUnlock()
	if dst != nil {
		_, _ = m.udpConn.WriteToUDP(raw, dst)
	} else if sender != "" && m.missBudget.Allow() {
		m.onRelayMiss(sender, bytesToNodeID(to[:]))
	}
	return nil
}

func (m *magicConn) routeLocked(peerID string) *peerRoute {
	r, ok := m.routes[peerID]
	if !ok {
		r = &peerRoute{
			peerAddr:   peerAddr{peerID},
			candidates: make(map[string]struct{}),
		}
		m.routes[peerID] = r
		if id, err := nodeIDToBytes(peerID); err == nil {
			m.byID[id] = r
		}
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
	m.udpToPeer[addrCopy.AddrPort()] = peerID

	if !r.directVerified || !r.directFresh(now) {
		r.provisionalAddr = nil
		r.provisionalAt = time.Time{}
		r.directAddr = addrCopy
		r.directVerified = true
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

func (m *magicConn) touchVerifiedDirect(peerID string, addr *net.UDPAddr, now time.Time) bool {
	if peerID == "" || addr == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routes[peerID]
	if !r.directLive(now) {
		return false
	}
	if !udpAddrEqual(r.directAddr, addr) {
		return false
	}
	r.directLastSeen = now
	return true
}

func (r *peerRoute) directFresh(now time.Time) bool {
	return r != nil && r.directAddr != nil && now.Sub(r.directLastSeen) < directPathExpiry
}

func (r *peerRoute) directReachable(now time.Time) bool {
	return r.directFresh(now) && (r.directVerified || now.Before(r.directPausedUntil))
}

func (r *peerRoute) directLive(now time.Time) bool {
	return r.directFresh(now) && r.directVerified && !now.Before(r.directPausedUntil)
}

func (m *magicConn) directAddrOf(peerID string, now time.Time) (*net.UDPAddr, time.Duration, bool) {
	if m.isPeerDirectBlocked != nil && m.isPeerDirectBlocked(peerID) {
		return nil, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.routes[peerID]
	if !r.directLive(now) {
		return nil, 0, false
	}
	return r.directAddr, r.directRTT, true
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

func (m *magicConn) beginProbe(peerID string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routes[peerID]
	if r == nil || len(r.candidates) == 0 || now.Sub(r.lastProbeAt) < 750*time.Millisecond {
		return false
	}
	r.lastProbeAt = now
	return true
}

// resetDirectForRoam shortens remaining direct-path lease to 2s after an OS
// network change: healthy paths renew immediately via Disco Pong while broken
// paths fall back to relay well before QUIC idles out.
func (m *magicConn) resetDirectForRoam() {
	cutoff := time.Now().Add(-(directPathExpiry - 2*time.Second))
	m.mu.Lock()
	for _, r := range m.routes {
		r.relaySelected = time.Time{}
		r.lastProbeAt = time.Time{}
		r.directPausedUntil = time.Time{}
		r.relaySince = time.Time{}
		r.learnedRelay = nil
		r.relayLastSeen = time.Time{}
		r.relayAddr = nil
		r.relayID = ""
		r.relayFailures = nil
		r.lastRepair = time.Time{}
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
		r.clearDirect()
	}
	m.mu.Unlock()
}

func (r *peerRoute) clearDirect() {
	r.directAddr = nil
	r.directVerified = false
	r.directSince = time.Time{}
	r.directLastSeen = time.Time{}
	r.provisionalAddr = nil
	r.provisionalAt = time.Time{}
	r.lastProbeAt = time.Time{}
	r.directPausedUntil = time.Time{}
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
	directActive := !directBlocked && r.directLive(now)
	relayActive := r.learnedRelay != nil && now.Sub(r.relayLastSeen) < relayPathExpiry
	if directActive {
		status.Mode = topology.MeshPathDirect
		status.Transport = "quic"
		status.Address = r.directAddr.String()
		status.LastSeenUnix = r.directLastSeen.Unix()
		status.DirectSinceUnix = r.directSince.Unix()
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
		if status.RelayNodeID == "" && relayActive {
			status.RelayNodeID = m.udpToPeer[r.learnedRelay.AddrPort()]
		}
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
