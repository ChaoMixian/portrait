package transport

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

func TestLossAndSilence(t *testing.T) {
	p := newPeerSession(sessionKey{"dst", topology.MeshUDP}, true, relayTestMux{})
	now := time.Now()
	p.since = now.Add(-10 * time.Second)
	p.lossyUntil.Store(now.Add(time.Second).UnixNano())
	if !p.healthy() || !p.needsAlternative() {
		t.Fatal("loss should trigger a standby while keeping the pinned path usable")
	}
	p.lossyUntil.Store(0)
	p.lastPong.Store(now.Add(-2 * time.Second).UnixNano())
	if !p.needsAlternative() {
		t.Fatal("missed heartbeat did not trigger a standby without fresh RTT samples")
	}
	if p.probeLate(now) {
		t.Fatal("idle session reported a late probe without sending one")
	}
	p.lastProbe.Store(now.Add(-time.Second).UnixNano())
	if !p.probeLate(now) {
		t.Fatal("unanswered probe was not detected")
	}
}

func TestDegradationRequiresBetterCarrier(t *testing.T) {
	var udp, tcp pathQuality
	for range 8 {
		udp.observeRTT(20)
		tcp.observeRTT(300)
	}
	udp.observeRTT(250)
	udp.observeRTT(250)
	if udp.degradedStreak.Load() < minDegradedCount || udp.chooseTCP(&tcp, topology.MeshAuto) {
		t.Fatal("UDP degradation should trigger probing while retaining the faster path")
	}
	tcp.resetRTT()
	tcp.observeRTT(20)
	if tcp.healthyStreak.Load() != 0 || tcp.rttReady.Load() {
		t.Fatal("recovery inherited pre-outage samples")
	}
}

func TestMigrationAfterSustainedDelay(t *testing.T) {
	id, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatal(err)
	}
	s := newRelayTestService()
	s.opts.Identity = id
	s.opts.CRDT = topology.NewCRDT(id)
	udp := newPeerSession(sessionKey{"dst", topology.MeshUDP}, true, relayTestMux{})
	tcp := newPeerSession(sessionKey{"dst", topology.MeshTCP}, true, relayTestMux{})
	now := time.Now()
	for _, p := range []*peerSession{udp, tcp} {
		p.since = now.Add(-10 * time.Second)
		p.supportsFlow = true
		s.peers[p.sessionKey] = p
	}
	f := &flow{key: flowKey{peer: "dst"}, session: udp, lanes: []*flowLane{{}}, outstanding: 1}
	target := func() *peerSession {
		return s.migrationTarget(f, now, make(map[*peerSession]flowTarget))
	}
	for range 10 {
		udp.observeRTT(20)
		tcp.observeRTT(30)
	}
	udp.observeRTT(200)
	if target() != nil {
		t.Fatal("one spike triggered migration")
	}
	for range 10 {
		udp.observeRTT(200)
	}
	if target() != tcp {
		t.Fatal("sustained delay ignored after the moving average settled")
	}
	f.lastMove = now.Add(-time.Second)
	if target() != nil {
		t.Fatal("quality change bypassed cooldown")
	}
	f.lanes = nil
	if target() != tcp {
		t.Fatal("cooldown blocked detached flow recovery")
	}
	// TCP may reconnect before the first reply from a recovering UDP path.
	f.session = tcp
	f.lanes = []*flowLane{{}}
	f.lastMove = now.Add(-switchHysteresis)
	udp.resetRTT()
	udp.observeRTT(30)
	if target() != nil {
		t.Fatal("returned to UDP before confirming recovery")
	}
	for range minHealthyCount {
		udp.observeRTT(30)
	}
	if target() != udp {
		t.Fatal("flow stayed on fallback TCP after comparable UDP recovered")
	}
}

func TestPathSelectionUnderLoad(t *testing.T) {
	var udp, tcp pathQuality
	udp.observeRTT(80)
	tcp.observeRTT(78)
	udp.observeRTT(500)
	if udp.chooseTCP(&tcp, topology.MeshAuto) {
		t.Fatal("a single spike changed carriers")
	}
	udp.observeRTT(180)
	if !udp.chooseTCP(&tcp, topology.MeshAuto) {
		t.Fatal("sustained UDP delay ignored")
	}
	udp.observeRTT(92)
	udp.observeRTT(92)
	if !udp.chooseTCP(&tcp, topology.MeshAuto) {
		t.Fatal("oscillation near the switching threshold")
	}
	udp.observeRTT(80)
	udp.observeRTT(80)
	if udp.chooseTCP(&tcp, topology.MeshAuto) {
		t.Fatal("UDP did not recover")
	}
	if !udp.chooseTCP(&tcp, topology.MeshTCP) {
		t.Fatal("healthy TCP preference ignored")
	}
	tcp.observeRTT(280)
	tcp.observeRTT(290)
	if udp.chooseTCP(&tcp, topology.MeshTCP) {
		t.Fatal("severe TCP degradation ignored")
	}
	tcp.observeRTT(78)
	tcp.observeRTT(78)
	tcp.updateCounters(time.Now(), 24, 4, false)
	if udp.chooseTCP(&tcp, topology.MeshTCP) {
		t.Fatal("TCP retransmissions ignored")
	}
	tcp.updateCounters(time.Now(), 130, 34, true)
	if !udp.chooseTCP(&tcp, topology.MeshTCP) {
		t.Fatal("loss from a previous outage affected recovery")
	}
}

func TestBulkPacingWindow(t *testing.T) {
	var p bulkPacer
	now := time.Now()
	const step = 240 << 10
	p.sample(now, 0, 80*time.Millisecond, false)
	p.sample(now.Add(time.Second), step, 300*time.Millisecond, false)
	if p.bytesPerSecond.Load() != 0 {
		t.Fatal("bulk-only traffic was throttled")
	}
	p.lastShort.Store(now.Add(2 * time.Second).UnixNano())
	p.sample(now.Add(2*time.Second), 2*step, 300*time.Millisecond, false)
	if limit := p.bytesPerSecond.Load(); limit == 0 || limit > step {
		t.Fatalf("unexpected congested rate %d", limit)
	}
	p.sample(now.Add(4*time.Second), 4*step, 80*time.Millisecond, false)
	if p.bytesPerSecond.Load() != 0 {
		t.Fatal("budget remained after interactive traffic stopped")
	}
}

func TestPacedWriteDeadlineAndRecovery(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	p := &bulkPacer{next: time.Now().Add(10 * time.Second)}
	p.bytesPerSecond.Store(200 << 10)
	stream := &pacedStream{Conn: left, pacer: p}
	defer stream.Close()
	payload := bytes.Repeat([]byte("portrait"), 1500)
	done := make(chan error, 1)
	go func() { _, err := stream.Write(payload); done <- err }()
	waitForCondition(t, time.Second, "bulk writer waiting for budget", func() bool {
		stream.deadlineMu.Lock()
		defer stream.deadlineMu.Unlock()
		return stream.wake != nil
	})
	if err := stream.SetWriteDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("deadline did not interrupt pacing")
	}
	if err := stream.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	p.next = time.Now()
	go func() { _, err := stream.Write(payload); done <- err }()
	got := make([]byte, len(payload))
	_ = right.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(right, got); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("paced write corrupted: %v", err)
	}
}
