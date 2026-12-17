package transport

import (
	"net"
	"sort"
	"time"

	"portrait/internal/topology"
)

type relayFailure struct {
	at       time.Time
	reported bool
}

func (failure relayFailure) active(now time.Time) bool {
	return now.Sub(failure.at) < 12*time.Second
}

// Report an unavailable second hop over the authenticated control stream.
// A delayed report from a previous relay cannot invalidate its replacement.
func (s *Service) reportRelayMiss(sender, target string) {
	if p := s.liveSession(sender); p != nil {
		go p.send(controlMessage{Type: ctrlRelayUnavailable, TargetID: target})
	}
}

func (m *magicConn) rejectRelay(target, relay string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if route := m.routes[target]; route != nil && route.relayID == relay {
		route.penalizeRelay(relay, now, true)
		route.relaySelected = time.Time{}
		route.lastRepair = now
	}
}

// A removed first hop immediately invalidates all cached routes using it.
func (m *magicConn) forgetRelay(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.routes {
		if r.relayID == id {
			r.penalizeRelay(id, time.Now(), false)
			r.relayID = ""
			r.relayAddr = nil
			r.relaySelected = time.Time{}
		}
		if r.learnedRelay != nil && m.udpToPeer[r.learnedRelay.AddrPort()] == id {
			r.learnedRelay = nil
		}
	}
}

// Remember each broken onward path independently. Otherwise two bad relays
// can alternate forever while a third working route is available.
func (r *peerRoute) penalizeRelay(id string, now time.Time, reported bool) {
	if r.relayFailures == nil {
		r.relayFailures = make(map[string]relayFailure)
	}
	for peer, failure := range r.relayFailures {
		if !failure.active(now) {
			delete(r.relayFailures, peer)
		}
	}
	r.relayFailures[id] = relayFailure{
		at:       now,
		reported: reported || r.relayFailures[id].reported,
	}
}

// A live first hop can have a broken onward path. Rotate only the affected
// destination. Keep using the same QUIC session and virtual peer address.
func (s *Service) repairUDP(p *peerSession, now time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.magic
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routes[p.nodeID]
	if r == nil || s.peers[p.sessionKey] != p || p.isClosed() || p.silence(now) <= p.heartbeatTimeout() {
		return
	}
	// Allow a retransmission on the new route before rotating again.
	if now.Sub(r.lastRepair) < 3*time.Second || now.Sub(r.relaySince) < 300*time.Millisecond {
		return
	}
	r.lastRepair = now
	direct := r.directLive(now)
	if !direct && r.relayID != "" {
		r.penalizeRelay(r.relayID, now, false)
	}
	if s.chooseRelayLocked(r, now) == nil {
		return
	}
	if direct {
		// Only a new bidirectional discovery proof can restore direct UDP.
		r.directVerified = false
		r.lastProbeAt = time.Time{}
		r.directPausedUntil = now.Add(time.Second)
	}
	s.notifyStatus()
}

type relayCandidate struct {
	nodeID         string
	addr           *net.UDPAddr
	hopRTT         time.Duration
	current, lossy bool
	failure        relayFailure
}

func (candidate relayCandidate) preferFallback(other relayCandidate) bool {
	if candidate.failure.reported != other.failure.reported {
		return !candidate.failure.reported
	}
	if candidate.current != other.current {
		return candidate.current
	}
	return candidate.failure.at.Before(other.failure.at)
}

func (s *Service) selectBestRelay(targetID string) *net.UDPAddr {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.magic.mu.Lock()
	defer s.magic.mu.Unlock()
	return s.chooseRelayLocked(s.magic.routeLocked(targetID), time.Now())
}

// Selection and cache update are atomic with respect to losing a first hop.
// Hold s.mu for reading before taking the magic connection's write lock.
func (s *Service) chooseRelayLocked(target *peerRoute, now time.Time) *net.UDPAddr {
	candidates := make([]relayCandidate, 0, len(s.peers))
	var fallback relayCandidate
	for key, p := range s.peers {
		id := key.nodeID
		if id == target.nodeID || s.blockDirect[id] || !p.healthy() {
			continue
		}
		// Count a dual-protocol peer once. Only a recently verified UDP
		// endpoint can carry a QUIC packet, even when TCP is preferred.
		if key.protocol == topology.MeshTCP && s.peers[sessionKey{id, topology.MeshUDP}].healthy() {
			continue
		}
		route := s.magic.routes[id]
		if !route.directLive(now) {
			continue
		}
		onward := freshRelayTelemetry(s.telemetry[id], now.Unix()).PeerPaths[target.nodeID]
		if onward.Mode == topology.MeshPathRelayed && id != target.relayID {
			continue
		}
		hop := route.directRTT
		if hop <= 0 {
			hop = time.Duration(p.rttMs.Load()) * time.Millisecond
		}
		if hop <= 0 {
			hop = 50 * time.Millisecond
		}
		c := relayCandidate{nodeID: id, addr: route.directAddr, hopRTT: hop}
		c.current = target.relayID == id
		c.failure = target.relayFailures[id]
		if c.failure.active(now) {
			if target.relayLastSeen.After(c.failure.at) && udpAddrEqual(target.learnedRelay, c.addr) {
				c.failure.reported = false
			}
			if fallback.addr == nil || c.preferFallback(fallback) {
				fallback = c
			}
			continue
		}
		c.lossy = key.protocol == topology.MeshUDP && p.lossy()
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 && fallback.addr != nil {
		candidates = append(candidates, fallback)
	}
	id, addr, _ := pickBestRelay(target.nodeID, candidates, s.telemetry, s.opts.CRDT)
	if id != target.relayID {
		target.relaySince = now
	}
	target.relayID, target.relayAddr = id, addr
	target.relaySelected = now
	udp := s.peers[sessionKey{target.nodeID, topology.MeshUDP}]
	target.relayRedundancy = udp.needsRelayCopies(now, target.relaySince)
	return addr
}

// Loss compounds over two hops. Limit redundancy to small windows on a
// degraded path or the first two seconds of a slow relay handoff.
func (p *peerSession) needsRelayCopies(now, since time.Time) bool {
	if p.isClosed() {
		return false
	}
	starting := now.Sub(since) < 2*time.Second && p.rttMs.Load() > 50
	if !starting && !p.lossy() && !p.stalled(now) {
		return false
	}
	q, ok := p.conn.(quicMux)
	return ok && q.ConnectionStats().CongestionWindow < 32<<10
}

func pickBestRelay(targetID string, candidates []relayCandidate, telemetry map[string]topology.NodeTelemetry, crdt *topology.CRDT) (string, *net.UDPAddr, bool) {
	now := time.Now().Unix()
	targetTel := freshRelayTelemetry(telemetry[targetID], now)

	// Rank candidate relays so a nearby NAT peer on the same LAN does not
	// hijack relay traffic from a node that can actually reach targetID:
	//   tier 0: candidate has a verified direct path to targetID (rank by total RTT)
	//   tier 1: candidate is publicly/cone reachable or advertises a static endpoint
	//   tier 2: any other directly connected peer (bootstrap fallback)
	var bestID string
	var bestAddr *net.UDPAddr
	bestTier := 6
	var incumbent relayCandidate
	var currentTier int
	var currentRTT time.Duration
	var bestRTT time.Duration
	for _, cand := range candidates {
		candTel := freshRelayTelemetry(telemetry[cand.nodeID], now)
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
		if cand.lossy {
			tier += 3
		}
		if cand.current {
			incumbent, currentTier, currentRTT = cand, tier, scoreRTT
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
	if incumbent.addr != nil && currentTier == bestTier && !isSignificantlyFaster(bestRTT, currentRTT) {
		return incumbent.nodeID, incumbent.addr, true
	}
	return bestID, bestAddr, bestAddr != nil
}

func freshRelayTelemetry(tel topology.NodeTelemetry, now int64) topology.NodeTelemetry {
	if !tel.Online || tel.LastSeenUnix == 0 || now-tel.LastSeenUnix > 25 {
		return topology.NodeTelemetry{}
	}
	return tel
}

func hasDirectPeerPath(tel topology.NodeTelemetry, peerID string) bool {
	if peerID == "" {
		return false
	}
	path := tel.PeerPaths[peerID]
	return path.Mode == topology.MeshPathDirect && path.Transport != "tcp"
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

// RelayPeers ranks fallback overlay hops for a particular destination. The
// endpoint itself and explicit via nodes are filtered by the overlay router.
func (s *Service) RelayPeers(target string) []string {
	type hop struct {
		id               string
		rtt              int64
		reachable, lossy bool
	}
	peers := s.snapshotSessions(target)
	hops := make([]hop, 0, len(peers))
	now := time.Now().Unix()
	s.mu.RLock()
	destination := freshRelayTelemetry(s.telemetry[target], now)
	for _, peer := range peers {
		tel := freshRelayTelemetry(s.telemetry[peer.nodeID], now)
		second := peerTelemetryRTT(tel, target, destination, peer.nodeID)
		first := peer.rttMs.Load()
		if first <= 0 {
			first = 50
		}
		hops = append(hops, hop{id: peer.nodeID, rtt: first + second.Milliseconds(), reachable: second > 0, lossy: peer.lossy()})
	}
	s.mu.RUnlock()
	sort.Slice(hops, func(i, j int) bool {
		a, b := hops[i], hops[j]
		if a.reachable != b.reachable {
			return a.reachable
		}
		if a.lossy != b.lossy {
			return !a.lossy
		}
		if a.rtt != b.rtt {
			return a.rtt < b.rtt
		}
		return a.id < b.id
	})
	ids := make([]string, len(hops))
	for i, h := range hops {
		ids[i] = h.id
	}
	return ids
}
