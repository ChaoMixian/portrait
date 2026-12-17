package transport

import (
	"math"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

// The control reader owns the sample history. Dialers and stream openers
// only read the published measurements, scoped to this session's lifetime.
type pathQuality struct {
	lastPong       atomic.Int64
	lastTraffic    atomic.Int64
	lastProbe      atomic.Int64
	probeSending   atomic.Bool
	rttMs          atomic.Int64
	rttReady       atomic.Bool  // Median filter has at least two samples.
	rttEMA         atomic.Int64 // Exponential moving average for smoothing
	rttDeviation   atomic.Int64 // Smoothed absolute RTT deviation in milliseconds
	lossyUntil     atomic.Int64
	selectedTCP    atomic.Bool
	previousRTT    int64
	sentPackets    uint64
	lostPackets    uint64
	healthyStreak  atomic.Int64 // Consecutive healthy observations
	degradedStreak atomic.Int64 // Consecutive degraded observations
}

const (
	minDegradedCount = 2
	minHealthyCount  = 3
	minProbeInterval = 500 * time.Millisecond
	maxProbeInterval = 3 * time.Second
	emaAlpha         = 0.3
	switchHysteresis = 5 * time.Second
)

func (q *pathQuality) timeout() time.Duration {
	rtt := time.Duration(q.rttMs.Load()) * time.Millisecond
	deviation := time.Duration(q.rttDeviation.Load()) * time.Millisecond
	return min(8*time.Second, 2*time.Second+4*rtt+2*deviation)
}

func (p *peerSession) healthy() bool {
	if p.isClosed() {
		return false
	}
	// Loss influences carrier selection, but a pinned stream can still use it.
	now := time.Now()
	return now.Sub(p.since) < 3*time.Second || p.silence(now) < p.timeout()
}

func (q *pathQuality) degraded() bool {
	return q.lossy() || q.degradedStreak.Load() >= minDegradedCount
}

func (p *peerSession) needsAlternative() bool {
	// A silent path produces no new RTT or loss samples.
	return p.isClosed() || p.degraded() || p.silence(time.Now()) > p.heartbeatTimeout()
}

func (p *peerSession) heartbeatTimeout() time.Duration {
	rtt := time.Duration(p.rttEMA.Load()) * time.Millisecond
	return 1500*time.Millisecond + 2*rtt
}

func (p *peerSession) silence(now time.Time) time.Duration {
	return now.Sub(time.Unix(0, max(p.lastTraffic.Load(), p.lastPong.Load())))
}

func (p *peerSession) probeLate(now time.Time) bool {
	probe := p.lastProbe.Load()
	if probe <= max(p.lastPong.Load(), p.lastTraffic.Load()) {
		return false
	}
	rtt := time.Duration(p.rttEMA.Load()) * time.Millisecond
	deviation := time.Duration(p.rttDeviation.Load()) * time.Millisecond
	return now.Sub(time.Unix(0, probe)) > 300*time.Millisecond+3*rtt+2*deviation
}

func (p *peerSession) stalled(now time.Time) bool {
	if p.isClosed() {
		return true
	}
	rtt := time.Duration(p.rttEMA.Load()) * time.Millisecond
	deviation := time.Duration(p.rttDeviation.Load()) * time.Millisecond
	return p.silence(now) > 600*time.Millisecond+4*rtt+2*deviation
}

// Adaptive probing: probe more when degraded, less when stable.
func (p *peerSession) probeFlow(now time.Time) {
	if p.isClosed() || p.silence(now) < 200*time.Millisecond {
		return
	}
	last := time.Unix(0, p.lastProbe.Load())
	if now.Sub(last) < p.probeInterval() || !p.probeSending.CompareAndSwap(false, true) {
		return
	}
	p.lastProbe.Store(now.UnixNano())
	go func() {
		defer p.probeSending.Store(false)
		_ = p.send(controlMessage{Type: ctrlPing, Timestamp: time.Now().UnixNano()})
	}()
}

func (p *peerSession) probeInterval() time.Duration {
	if p.degraded() {
		return minProbeInterval
	}
	if p.healthyStreak.Load() >= 5 {
		return maxProbeInterval
	}
	return time.Second
}

// Reset sample history even on platforms without packet counters.
func (q *pathQuality) resetRTT() {
	q.rttReady.Store(false)
	q.rttMs.Store(0)
	q.rttEMA.Store(0)
	q.rttDeviation.Store(0)
	q.healthyStreak.Store(0)
	q.degradedStreak.Store(0)
}

func (q *pathQuality) observeRTT(ms int64) {
	if ms <= 0 {
		return
	}

	estimate := q.rttMs.Load()
	hasPrevious := estimate != 0
	if !hasPrevious {
		estimate = ms
		q.rttEMA.Store(ms)
		q.rttDeviation.Store(0)
	} else {
		// Compare against the previous baseline before incorporating this sample.
		ema, deviation := q.rttEMA.Load(), q.rttDeviation.Load()
		if q.lossy() || ms > ema+2*deviation+50 {
			q.degradedStreak.Add(1)
			q.healthyStreak.Store(0)
		} else {
			q.healthyStreak.Add(1)
			q.degradedStreak.Store(0)
		}
		newEMA := int64(emaAlpha*float64(ms) + (1-emaAlpha)*float64(ema))
		q.rttEMA.Store(newEMA)
		delta := math.Abs(float64(ms - newEMA))
		q.rttDeviation.Store(int64(emaAlpha*delta + (1-emaAlpha)*float64(deviation)))

		// Median of two consecutive samples and the previous estimate.
		low, high := min(ms, q.previousRTT), max(ms, q.previousRTT)
		estimate = max(low, min(high, estimate))
	}
	q.previousRTT = ms
	q.rttMs.Store(estimate)
	q.rttReady.Store(hasPrevious)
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

	severe := packets >= 20 && losses >= 3 && losses*7 >= packets
	if packets < 80 && !severe {
		return
	}

	// Mark as lossy if loss rate >= 4%
	if severe || losses*100 >= packets*4 {
		q.lossyUntil.Store(now.Add(8 * time.Second).UnixNano())
		q.healthyStreak.Store(0)
	}
	q.sentPackets, q.lostPackets = sent, lost
}

func (q *pathQuality) lossy() bool { return q.lossyUntil.Load() > time.Now().UnixNano() }

// Keep a TCP advantage only while it exceeds both exit margins.
func keepTCP(udpRTT, tcpRTT int64) bool {
	return tcpRTT+5 < udpRTT && tcpRTT*10 < udpRTT*9
}

func (udp *pathQuality) chooseTCP(tcp *pathQuality, pref topology.MeshTransport) bool {
	udpLoss, tcpLoss := udp.lossy(), tcp.lossy()
	if udpLoss != tcpLoss {
		return udpLoss
	}
	udpRTT, tcpRTT := udp.rttMs.Load(), tcp.rttMs.Load()
	if udpRTT == 0 || tcpRTT == 0 {
		return pref == topology.MeshTCP
	}
	// Override a preference only when both penalty thresholds are exceeded.
	if pref == topology.MeshTCP {
		return tcpRTT <= max(udpRTT*7/5, udpRTT+100)
	}
	if pref == topology.MeshUDP {
		return udpRTT > max(tcpRTT*7/5, tcpRTT+100)
	}

	// Degradation triggers probing. Compare measured paths before switching.
	if !udp.rttReady.Load() {
		return udp.selectedTCP.Load()
	}
	shouldUseTCP := tcpRTT+15 < udpRTT && tcpRTT*5 < udpRTT*4
	if udp.selectedTCP.Load() {
		shouldUseTCP = keepTCP(udpRTT, tcpRTT)
	}
	udp.selectedTCP.Store(shouldUseTCP)
	return shouldUseTCP
}
