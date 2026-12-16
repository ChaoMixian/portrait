package transport

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"portrait/internal/topology"
)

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
