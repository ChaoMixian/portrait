package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/overlay"
	"portrait/internal/topology"
)

func flowPair(t *testing.T, a, b *testNode, p topology.MeshTransport) (*flow, *flow) {
	t.Helper()
	c, err := a.svc.OpenStreamWithTransport(t.Context(), b.id.NodeID, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	var server net.Conn
	select {
	case incoming := <-b.svc.dataAcceptCh:
		server = incoming.conn
	case <-time.After(5 * time.Second):
		t.Fatal("flow did not reach peer")
	}
	t.Cleanup(func() { _ = server.Close() })
	return c.(*flow), server.(*flow)
}

func awaitCarrier(t *testing.T, c, d *flow, protocol topology.MeshTransport) {
	t.Helper()
	network := "portrait"
	if protocol == topology.MeshTCP {
		network = "tcp"
	}
	waitForCondition(t, 9*time.Second, "both ends migrated to "+string(protocol), func() bool { return c.RemoteAddr().Network() == network && d.RemoteAddr().Network() == network })
}

func TestLiveFlowMigration(t *testing.T) {
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatal(err)
	}
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	waitForCondition(t, 5*time.Second, "UDP", func() bool {
		return len(a.crdt.Snapshot(nil).Nodes) == 2 && a.svc.sessionFor(sessionKey{b.id.NodeID, topology.MeshUDP}).healthy()
	})
	c, d := flowPair(t, a, b, topology.MeshAuto)
	awaitCarrier(t, c, d, topology.MeshUDP)
	deadline := time.Now().Add(30 * time.Second)
	_ = c.SetDeadline(deadline)
	_ = d.SetDeadline(deadline)
	// Fill both retransmit windows and leave the first frame partially read.
	// There must be exactly one delivery of each byte after either handoff.
	left, right := make([]byte, 3*flowWindow+41), make([]byte, 3*flowWindow+93)
	rand.Read(left)
	rand.Read(right)
	done := make(chan error, 2)
	send := func(c *flow, payload []byte) {
		_, err := c.Write(payload)
		if err == nil {
			err = c.CloseWrite()
		}
		done <- err
	}
	go send(c, left)
	go send(d, right)
	check := func(c net.Conn, want []byte) {
		t.Helper()
		got := make([]byte, len(want))
		if n, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("stream mismatch after %d bytes: %v", n, err)
		}
	}
	check(c, right[:113])
	check(d, left[:117])
	a.svc.SetBlockDirectPeer(b.id.NodeID, true)
	b.svc.SetBlockDirectPeer(a.id.NodeID, true)
	awaitCarrier(t, c, d, topology.MeshTCP)
	check(c, right[113:flowWindow+211])
	check(d, left[117:flowWindow+219])
	a.svc.SetBlockDirectPeer(b.id.NodeID, false)
	b.svc.SetBlockDirectPeer(a.id.NodeID, false)
	// Lose the active TCP connection while writes are in flight.
	if p := a.svc.sessionFor(sessionKey{b.id.NodeID, topology.MeshTCP}); p != nil {
		p.close()
	}
	awaitCarrier(t, c, d, topology.MeshUDP)
	check(c, right[flowWindow+211:])
	check(d, left[flowWindow+219:])
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, stream := range []*flow{c, d} {
		if n, err := stream.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Fatalf("expected clean EOF, got %d %v", n, err)
		}
		_ = stream.Close()
	}
	waitForCondition(t, 3*time.Second, "stream cleanup", func() bool { return a.svc.findFlow(c.key) == nil && b.svc.findFlow(d.key) == nil })
	if len(b.svc.dataAcceptCh) != 0 {
		t.Fatal("migration opened another application request")
	}
}

func TestFlowPreferencePinAndDeadline(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	waitForCondition(t, 5*time.Second, "sync", func() bool { return len(a.crdt.Snapshot(nil).Nodes) == 2 })
	c, d := flowPair(t, a, b, "")
	fixed, other := flowPair(t, a, b, topology.MeshTCP)
	for _, protocol := range []topology.MeshTransport{topology.MeshTCP, topology.MeshUDP, topology.MeshTCP, topology.MeshUDP} {
		n, _ := a.crdt.GetNode(a.id.NodeID)
		n.MeshTransport = protocol
		if _, err := a.crdt.PutNode(n); err != nil {
			t.Fatal(err)
		}
		awaitCarrier(t, c, d, protocol)
		if fixed.RemoteAddr().Network() != "tcp" || other.RemoteAddr().Network() != "tcp" {
			t.Fatal("fixed TCP stream changed protocol")
		}
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("read deadline: %v", err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := d.Write([]byte(protocol)); err != nil {
			t.Fatal(err)
		}
		var buf [3]byte
		if _, err := io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != string(protocol) {
			t.Fatalf("reply: %q %v", buf, err)
		}
	}
	_ = c.SetWriteDeadline(time.Now().Add(150 * time.Millisecond))
	if n, err := c.Write(make([]byte, flowWindow+1)); n != flowWindow || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("window overflow: %d %v", n, err)
	}
}

func TestLostTCPLaneRequeuesUnacknowledgedFrames(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	waitForCondition(t, 5*time.Second, "sync", func() bool { return len(a.crdt.Snapshot(nil).Nodes) == 2 })
	c, d := flowPair(t, a, b, topology.MeshTCP)
	c.session.lossyUntil.Store(time.Now().Add(5 * time.Second).UnixNano())
	deadline := time.Now().Add(10 * time.Second)
	_ = c.SetDeadline(deadline)
	_ = d.SetDeadline(deadline)
	payload := make([]byte, flowWindow*2)
	rand.Read(payload)
	sent := make(chan error, 1)
	go func() {
		_, err := c.Write(payload)
		if err == nil {
			err = c.CloseWrite()
		}
		sent <- err
	}()
	// Hold back application ACKs until the auxiliary lanes have been opened.
	waitForCondition(t, 4*time.Second, "auxiliary TCP lanes", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.lanes) == maxAux+1 })
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(d, buf[:flowWindow]); err != nil {
		t.Fatal(err)
	}
	var lost net.Conn
	waitForCondition(t, 2*time.Second, "auxiliary lane with data", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, l := range c.lanes {
			if aux, ok := l.Conn.(*auxConn); ok && l.pending > 0 {
				lost = aux.Conn
				return true
			}
		}
		return false
	})
	_ = lost.Close()
	if _, err := io.ReadFull(d, buf[flowWindow:]); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, buf) {
		t.Fatal("auxiliary lane loss corrupted the byte stream")
	}
	if _, err := d.Read(buf[:1]); err != io.EOF {
		t.Fatalf("half-close: %v", err)
	}
	waitForCondition(t, 2*time.Second, "standalone FIN acknowledged", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.sent) == 0
	})
	if _, err := d.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil || string(buf[:2]) != "ok" {
		t.Fatal("reply after half-close failed", err)
	}
	_ = c.Close()
	_ = d.Close()
	waitForCondition(t, 3*time.Second, "aux slots reclaimed", func() bool { return len(c.session.auxSlots) == 0 && len(d.session.auxSlots) == 0 })
}

// Exercise the public overlay entry point. Resuming an established stream
// must not run the service handler or its request header a second time.
func TestOverlaySessionMigratesOnce(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	client := overlay.New(overlay.Options{SelfNodeID: a.id.NodeID, Transport: a.svc})
	server := overlay.New(overlay.Options{SelfNodeID: b.id.NodeID, Transport: b.svc})
	defer client.Close()
	defer server.Close()
	var starts atomic.Int32
	server.RegisterService("echo", func(context.Context, json.RawMessage) (overlay.ServiceSession, error) {
		starts.Add(1)
		return func(c net.Conn) { _, _ = io.Copy(c, c) }, nil
	})
	waitForCondition(t, 5*time.Second, "sync", func() bool { return len(a.crdt.Snapshot(nil).Nodes) == 2 })
	c, err := client.DialService(t.Context(), b.id.NodeID, "echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(12 * time.Second))
	for _, protocol := range []topology.MeshTransport{topology.MeshUDP, topology.MeshTCP, topology.MeshUDP} {
		node, _ := a.crdt.GetNode(a.id.NodeID)
		node.PeerTransports = map[string]topology.MeshTransport{b.id.NodeID: protocol}
		if _, err := a.crdt.PutNode(node); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, "service handoff", func() bool { return (c.RemoteAddr().Network() == "tcp") == (protocol == topology.MeshTCP) })
		payload := make([]byte, 128<<10)
		rand.Read(payload)
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(payload))
		if _, err := io.ReadFull(c, reply); err != nil || !bytes.Equal(reply, payload) {
			t.Fatalf("echo over %s: %v", protocol, err)
		}
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("service started %d times", got)
	}
}

func TestLegacyQUICFallback(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	id, _ := pcrypto.GenerateNodeIdentity()
	legacy, err := New(Options{Identity: id, NetworkKey: key, CRDT: topology.NewCRDT(id), ListenAddr: "127.0.0.1:0", DisableRoamMonitor: true})
	if err != nil {
		t.Fatal(err)
	}
	legacy.serverTLS.NextProtos = []string{meshALPN}
	legacy.clientTLS.NextProtos = []string{meshALPN}
	if err := legacy.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	a := newTestNode(t, "a", key, []string{legacy.ListenAddr()})
	waitForCondition(t, 4*time.Second, "legacy QUIC peer", func() bool { return a.svc.liveSession(id.NodeID) != nil })
	c, err := a.svc.OpenStream(t.Context(), id.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.(*flow); ok {
		t.Fatal("legacy stream requires v2 framing")
	}
	_, server, err := legacy.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	_ = server.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte("v1")); err != nil {
		t.Fatal(err)
	}
	var data [2]byte
	if _, err := io.ReadFull(server, data[:]); err != nil || string(data[:]) != "v1" {
		t.Fatalf("legacy read %q %v", data, err)
	}
}

func TestShutdownInterruptsBlockedFlow(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	waitForCondition(t, 5*time.Second, "sync", func() bool { return len(a.crdt.Snapshot(nil).Nodes) == 2 })
	c, _ := flowPair(t, a, b, topology.MeshAuto)
	a.svc.SetBlockDirectPeer(b.id.NodeID, true)
	finished := make(chan error, 1)
	go func() { _, err := c.Write(make([]byte, flowWindow+1)); finished <- err }()
	waitForCondition(t, time.Second, "outstanding write", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.outstanding == flowWindow })
	closed := make(chan struct{})
	go func() { _ = a.svc.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown blocked on carrier")
	}
	if err := <-finished; err == nil {
		t.Fatal("blocked write reported success")
	}
}

func TestFlowForwardingPartialFrameAndAckTail(t *testing.T) {
	key, _ := pcrypto.GenerateNetworkKey()
	a := newTestNode(t, "a", key, nil)
	b := newTestNode(t, "b", key, []string{a.svc.ListenAddr()})
	waitForCondition(t, 5*time.Second, "sync", func() bool { return len(a.crdt.Snapshot(nil).Nodes) == 2 })
	source, reader := flowPair(t, a, b, topology.MeshTCP)
	writer, sink := flowPair(t, b, a, topology.MeshTCP)
	for _, c := range []*flow{source, reader, writer, sink} {
		_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	}
	payload := make([]byte, 2*flowWindow+81)
	rand.Read(payload)
	done := make(chan error, 2)
	go func() { _, err := source.Write(payload); done <- err }()
	// Simulate a relay that has already consumed a prefix in the first frame.
	var prefix [37]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil || !bytes.Equal(prefix[:], payload[:len(prefix)]) {
		t.Fatal("invalid prefix", err)
	}
	go func() { _, err := io.Copy(writer, reader); done <- err }()
	got := make([]byte, len(payload)-len(prefix))
	if _, err := io.ReadFull(sink, got); err != nil || !bytes.Equal(got, payload[len(prefix):]) {
		t.Fatal("corrupt relayed bytes", err)
	}
	// Neither a reply nor FIN should be needed to release a partial ACK batch.
	waitForCondition(t, 2*time.Second, "tail ACK", func() bool {
		writer.mu.Lock()
		defer writer.mu.Unlock()
		return writer.outstanding == 0
	})
	_ = source.CloseWrite()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestFlowReplayWhilePreviousLaneIsWriting(t *testing.T) {
	original, alternate := new(flowLane), new(flowLane)
	f := &flow{lanes: []*flowLane{original}}
	frame := newFrame(flowChunk)
	rand.Read(frame.data)
	f.enqueue(frame)
	f.outstanding = flowChunk
	seq, _, first, _ := f.nextFrame(original)
	defer first.release()
	// Simulate a migration before the original writer returns. The new
	// header can carry a different reverse ACK while both writers are live.
	f.cursor = 0
	f.sent[0].lane = nil
	f.lanes = []*flowLane{alternate}
	f.consumed = 12
	seq2, ack, second, _ := f.nextFrame(alternate)
	defer second.release()
	if seq != seq2 || ack != 12 || second.storage == first.storage || !bytes.Equal(first.data, second.data) {
		t.Fatal("replay reused in-flight storage or changed bytes")
	}
	if !f.acknowledge(seq) || first.storage.refs.Load() != 1 {
		t.Fatal("ACK recycled a frame still being sent")
	}
}
