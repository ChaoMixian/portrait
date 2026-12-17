package transport

import (
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

// The control reader owns the sample history. Dialers and stream openers
// only read the published measurements, scoped to this session's lifetime.
type pathQuality struct {
	lastPong     atomic.Int64
	lastTraffic  atomic.Int64
	lastProbe    atomic.Int64
	probeSending atomic.Bool
	rttMs        atomic.Int64
	lossyUntil   atomic.Int64
	selectedTCP  atomic.Bool
	previousRTT  int64
	sentPackets  uint64
	lostPackets  uint64
}

// Allow more time on long-delay links, while preparing a standby after
// a late probe on a normally fast link.
func (q *pathQuality) timeout() time.Duration {
	return min(6*time.Second, 2500*time.Millisecond+3*time.Duration(q.rttMs.Load())*time.Millisecond)
}

func (p *peerSession) healthy() bool {
	return !p.isClosed() && time.Since(time.Unix(0, p.lastPong.Load())) < p.timeout()
}

func (p *peerSession) needsAlternative() bool {
	if p.isClosed() || p.lossy() {
		return true
	}
	return time.Since(time.Unix(0, p.lastPong.Load())) > p.heartbeatTimeout() || p.rttMs.Load() >= 150
}

func (p *peerSession) heartbeatTimeout() time.Duration {
	return probeAfter + 2*time.Duration(p.rttMs.Load())*time.Millisecond
}

// Data and acknowledgements on an active flow prove the carrier is alive.
// When they stop, probe once per session (even with many open streams).
// Keep the slower expiry for pinned streams and for a missing standby.
func (p *peerSession) silence(now time.Time) time.Duration {
	return now.Sub(time.Unix(0, max(p.lastTraffic.Load(), p.lastPong.Load())))
}

func (p *peerSession) probeLate(now time.Time) bool {
	rtt := time.Duration(p.rttMs.Load()) * time.Millisecond
	return p.silence(now) > 150*time.Millisecond+2*rtt
}

func (p *peerSession) stalled(now time.Time) bool {
	rtt := time.Duration(p.rttMs.Load()) * time.Millisecond
	return p.isClosed() || p.silence(now) > 300*time.Millisecond+3*rtt
}

func (p *peerSession) probeFlow(now time.Time) {
	if p.isClosed() || p.silence(now) < 100*time.Millisecond {
		return
	}
	last := p.lastProbe.Load()
	interval := max(150*time.Millisecond, time.Duration(p.rttMs.Load())*time.Millisecond)
	if now.Sub(time.Unix(0, last)) < interval || !p.probeSending.CompareAndSwap(false, true) {
		return
	}
	p.lastProbe.Store(now.UnixNano())
	go func() {
		defer p.probeSending.Store(false)
		_ = p.send(controlMessage{Type: ctrlPing, Timestamp: time.Now().UnixNano()})
	}()
}

// Filter one-off spikes using the median of the previous estimate and
// two consecutive samples. A sustained improvement replaces the old RTT
// in two probes instead of decaying slowly after an outage.
func (q *pathQuality) observeRTT(ms int64) {
	estimate := q.rttMs.Load()
	if estimate == 0 {
		estimate = ms
	} else {
		low, high := min(ms, q.previousRTT), max(ms, q.previousRTT)
		estimate = max(low, min(high, estimate))
	}
	q.previousRTT = ms
	q.rttMs.Store(estimate)
}

// A black hole can cause loss to be declared only when the first ACK
// returns. Start a new window after recovery, excluding that outage.
func (q *pathQuality) updateCounters(now time.Time, sent, lost uint64, recovered bool) {
	if recovered {
		q.sentPackets, q.lostPackets = sent, lost
		q.lossyUntil.Store(0)
		return
	}
	q.observeLoss(now, sent, lost)
}

// Use a smaller sample for severe loss. QUIC can retract previous loss
// declarations when reordered packets arrive late.
func (q *pathQuality) observeLoss(now time.Time, sent, lost uint64) {
	if sent < q.sentPackets {
		q.sentPackets, q.lostPackets = sent, lost
		return
	}
	packets := sent - q.sentPackets
	losses := lost - min(lost, q.lostPackets)
	severe := packets >= 16 && losses >= 3 && losses*8 >= packets
	if packets < 64 && !severe {
		return
	}
	if severe || losses*100 >= packets*5 {
		q.lossyUntil.Store(now.Add(6 * time.Second).UnixNano())
	}
	q.sentPackets, q.lostPackets = sent, lost
}

func (q *pathQuality) lossy() bool { return q.lossyUntil.Load() > time.Now().UnixNano() }

func (udp *pathQuality) chooseTCP(tcp *pathQuality, pref topology.MeshTransport) bool {
	u, t := udp.rttMs.Load(), tcp.rttMs.Load()
	udpLoss, tcpLoss := udp.lossy(), tcp.lossy()
	if udpLoss != tcpLoss {
		pref = topology.MeshUDP
		if udpLoss {
			pref = topology.MeshTCP
		}
	}
	// Override a preference only for a sustained, large penalty. A zero RTT
	// means a new session still waiting for its first probe.
	if pref == topology.MeshTCP {
		return u == 0 || t <= max(2*u, u+80)
	}
	if pref == topology.MeshUDP {
		return t > 0 && u > max(2*t, t+80)
	}
	if t == 0 || u == 0 {
		return false
	}
	// A smaller exit margin prevents repeated changes near the entry threshold.
	useTCP := t+15 < u && t*5 < u*4
	if udp.selectedTCP.Load() {
		useTCP = t+5 < u && t*10 < u*9
	}
	udp.selectedTCP.Store(useTCP)
	return useTCP
}
