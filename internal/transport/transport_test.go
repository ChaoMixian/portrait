package transport

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

type testNode struct {
	id   *pcrypto.NodeIdentity
	crdt *topology.CRDT
	svc  *Service
}

func newTestNode(t *testing.T, name string, networkKey []byte, seeds []string) *testNode {
	t.Helper()
	id, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("GenerateNodeIdentity(%s): %v", name, err)
	}
	crdt := topology.NewCRDT(id)
	svc, err := New(Options{
		Identity:           id,
		NetworkKey:         networkKey,
		ListenAddr:         "127.0.0.1:0",
		Seeds:              seeds,
		CRDT:               crdt,
		DisableRoamMonitor: true,
	})
	if err != nil {
		t.Fatalf("New(%s): %v", name, err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start(%s): %v", name, err)
	}
	t.Cleanup(func() {
		_ = svc.Close()
	})
	if _, err := crdt.PutNode(topology.Node{
		ID:             id.NodeID,
		Name:           name,
		AdvertiseAddrs: []string{svc.ListenAddr()},
	}); err != nil {
		t.Fatalf("PutNode(%s): %v", name, err)
	}
	return &testNode{id: id, crdt: crdt, svc: svc}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestSyncRelayAndPSKRejection(t *testing.T) {
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	wrongKey, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey(wrong): %v", err)
	}

	relay := newTestNode(t, "relay", key, nil)
	nodeA := newTestNode(t, "node-a", key, []string{relay.svc.ListenAddr()})
	nodeB := newTestNode(t, "node-b", key, []string{relay.svc.ListenAddr()})
	intruder := newTestNode(t, "intruder", wrongKey, []string{relay.svc.ListenAddr()})

	// Wait for CRDT sync across the 3 legitimate nodes.
	waitForCondition(t, 12*time.Second, "3 nodes synced on node-a", func() bool {
		snap := nodeA.crdt.Snapshot(nil)
		return len(snap.Nodes) == 3
	})
	waitForCondition(t, 12*time.Second, "3 nodes synced on node-b", func() bool {
		snap := nodeB.crdt.Snapshot(nil)
		return len(snap.Nodes) == 3
	})

	// Broadcast a connection entry from A and verify B receives it.
	entry, err := nodeA.crdt.PutConnection(topology.Connection{
		ID:           "conn-http",
		Name:         "http",
		Mode:         topology.ConnectionForward,
		ListenNodeID: nodeB.id.NodeID,
		ListenAddr:   "127.0.0.1:8080",
		TargetNodeID: nodeA.id.NodeID,
		TargetAddr:   "127.0.0.1:80",
	})
	if err != nil {
		t.Fatalf("PutConnection: %v", err)
	}
	nodeA.svc.BroadcastEntries([]topology.CRDTEntry{entry})

	waitForCondition(t, 8*time.Second, "connection broadcast reaches node-b", func() bool {
		snap := nodeB.crdt.Snapshot(nil)
		for _, conn := range snap.Connections {
			if conn.ID == "conn-http" {
				return true
			}
		}
		return false
	})

	// Verify intruder with wrong NetworkKey never connects or receives nodes.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := intruder.svc.DialPeer(ctx, relay.svc.ListenAddr()); err == nil {
		t.Fatalf("expected wrong-network-key DialPeer to fail, got nil")
	}
	if peers := intruder.svc.ConnectedPeers(); len(peers) != 0 {
		t.Fatalf("expected intruder to have 0 connected peers, got %v", peers)
	}
	if snap := intruder.crdt.Snapshot(nil); len(snap.Nodes) != 1 {
		t.Fatalf("expected intruder CRDT to contain only itself, got %d nodes", len(snap.Nodes))
	}
}

func TestDirectStreamRoundTrip(t *testing.T) {
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}

	nodeA := newTestNode(t, "node-a", key, nil)
	nodeB := newTestNode(t, "node-b", key, []string{nodeA.svc.ListenAddr()})

	waitForCondition(t, 10*time.Second, "node-a and node-b connected", func() bool {
		for _, p := range nodeA.svc.ConnectedPeers() {
			if p == nodeB.id.NodeID {
				return true
			}
		}
		return false
	})

	// Echo server on nodeA.
	errCh := make(chan error, 1)
	go func() {
		peerID, conn, err := nodeA.svc.AcceptStream()
		if err != nil {
			errCh <- err
			return
		}
		defer conn.Close()
		if peerID != nodeB.id.NodeID {
			errCh <- io.ErrUnexpectedEOF
			return
		}
		buf := make([]byte, 64)
		n, err := conn.Read(buf)
		if err != nil {
			errCh <- err
			return
		}
		_, err = conn.Write(bytes.ToUpper(buf[:n]))
		errCh <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := nodeB.svc.OpenStream(ctx, nodeA.id.NodeID)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer stream.Close()

	if _, err := stream.Write([]byte("hello portrait quic")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	reply, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(reply) != "HELLO PORTRAIT QUIC" {
		t.Fatalf("unexpected reply %q", string(reply))
	}
	if err := <-errCh; err != nil {
		t.Fatalf("accept side error: %v", err)
	}
}

func TestRelayAndSeamlessUpgradeToDirect(t *testing.T) {
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}

	relay := newTestNode(t, "relay", key, nil)
	nodeA := newTestNode(t, "node-a", key, []string{relay.svc.ListenAddr()})
	nodeB := newTestNode(t, "node-b", key, []string{relay.svc.ListenAddr()})

	// Block direct UDP between A and B immediately (simulating symmetric NATs).
	nodeA.svc.SetBlockDirectPeer(nodeB.id.NodeID, true)
	nodeB.svc.SetBlockDirectPeer(nodeA.id.NodeID, true)

	// Wait until A sees B connected via relay.
	waitForCondition(t, 15*time.Second, "node-a connects to node-b via relay", func() bool {
		st := nodeA.svc.StatusSnapshot()
		if st == nil {
			return false
		}
		p, ok := st.Peers[nodeB.id.NodeID]
		return ok && p.Mode == topology.MeshPathRelayed
	})

	// Open a long-lived stream over the relayed QUIC connection.
	acceptedCh := make(chan net.Conn, 1)
	acceptErrCh := make(chan error, 1)
	go func() {
		peerID, conn, err := nodeB.svc.AcceptStream()
		if err != nil {
			acceptErrCh <- err
			return
		}
		if peerID != nodeA.id.NodeID {
			conn.Close()
			acceptErrCh <- io.ErrUnexpectedEOF
			return
		}
		acceptedCh <- conn
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientStream, err := nodeA.svc.OpenStream(ctx, nodeB.id.NodeID)
	if err != nil {
		t.Fatalf("OpenStream via relay: %v", err)
	}
	defer clientStream.Close()

	// Send payload #1 while relayed.
	if _, err := clientStream.Write([]byte("before-upgrade")); err != nil {
		t.Fatalf("Write before-upgrade: %v", err)
	}

	var serverStream net.Conn
	select {
	case serverStream = <-acceptedCh:
		defer serverStream.Close()
	case err := <-acceptErrCh:
		t.Fatalf("AcceptStream: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for server AcceptStream")
	}

	buf := make([]byte, 64)
	n, err := serverStream.Read(buf)
	if err != nil {
		t.Fatalf("Read before-upgrade: %v", err)
	}
	if got := string(buf[:n]); got != "before-upgrade" {
		t.Fatalf("got %q, want before-upgrade", got)
	}

	// Unblock direct UDP between A and B: MagicConn should punch/verify direct UDP
	// and upgrade the underlying path WITHOUT dropping the live QUIC stream.
	nodeA.svc.SetBlockDirectPeer(nodeB.id.NodeID, false)
	nodeB.svc.SetBlockDirectPeer(nodeA.id.NodeID, false)

	waitForCondition(t, 12*time.Second, "node-a upgrades to direct UDP", func() bool {
		st := nodeA.svc.StatusSnapshot()
		if st == nil {
			return false
		}
		p, ok := st.Peers[nodeB.id.NodeID]
		return ok && p.Mode == topology.MeshPathDirect
	})

	// Send payload #2 on the EXACT SAME open stream after path upgrade!
	if _, err := clientStream.Write([]byte("after-upgrade")); err != nil {
		t.Fatalf("Write after-upgrade on same stream: %v", err)
	}
	n, err = serverStream.Read(buf)
	if err != nil {
		t.Fatalf("Read after-upgrade on same stream: %v", err)
	}
	if got := string(buf[:n]); got != "after-upgrade" {
		t.Fatalf("got %q, want after-upgrade", got)
	}
}

func TestPathHysteresisAndNATClassification(t *testing.T) {
	// 1. Hysteresis checks: require both >=15ms absolute improvement and >=20% relative gain.
	if !isSignificantlyFaster(2*time.Millisecond, 25*time.Millisecond) {
		t.Fatalf("expected 2ms LAN to beat 25ms WAN")
	}
	if isSignificantlyFaster(12*time.Millisecond, 20*time.Millisecond) {
		t.Fatalf("expected 12ms NOT to beat 20ms (only 8ms diff < 15ms margin)")
	}
	if isSignificantlyFaster(85*time.Millisecond, 100*time.Millisecond) {
		t.Fatalf("expected 85ms NOT to beat 100ms (85%% > 80%% threshold)")
	}
	if !isSignificantlyFaster(70*time.Millisecond, 100*time.Millisecond) {
		t.Fatalf("expected 70ms to beat 100ms (30ms >= 15ms and 70%% <= 80%%)")
	}

	// 2. NAT classification checks.
	coneInfo := classifyNAT([]string{"192.168.1.10:17071"}, 17071, []stunResult{
		{server: "s1", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 41000}},
		{server: "s2", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 41000}},
	})
	if coneInfo.Type != topology.MeshNATCone || !coneInfo.BehindNAT || coneInfo.PublicEndpoint != "203.0.113.10:41000" {
		t.Fatalf("unexpected cone NAT classification: %+v", coneInfo)
	}

	symInfo := classifyNAT([]string{"192.168.1.10:17071"}, 17071, []stunResult{
		{server: "s1", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 41000}},
		{server: "s2", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.10"), Port: 41005}},
	})
	if symInfo.Type != topology.MeshNATSymmetric || !symInfo.BehindNAT {
		t.Fatalf("unexpected symmetric NAT classification: %+v", symInfo)
	}

	openInfo := classifyNAT([]string{"203.0.113.20:17071"}, 17071, []stunResult{
		{server: "s1", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.20"), Port: 17071}},
		{server: "s2", addr: &net.UDPAddr{IP: net.ParseIP("203.0.113.20"), Port: 17071}},
	})
	if openInfo.Type != topology.MeshNATPublic || openInfo.BehindNAT {
		t.Fatalf("unexpected open NAT classification: %+v", openInfo)
	}

	// Peers acting as STUN servers classify NAT when external STUN is unreachable.
	lan := []string{"192.168.1.10:17071"}
	if got := classifyObserved(map[string]string{"a": "203.0.113.10:41000", "b": "203.0.113.11:52000"}, lan, 17071); got != topology.MeshNATSymmetric {
		t.Fatalf("expected symmetric from divergent peer observations, got %s", got)
	}
	if got := classifyObserved(map[string]string{"a": "203.0.113.10:41000", "b": "203.0.113.10:41000"}, lan, 17071); got != topology.MeshNATCone {
		t.Fatalf("expected cone from consistent peer observations, got %s", got)
	}
	if got := classifyObserved(map[string]string{"a": "203.0.113.20:17071"}, []string{"203.0.113.20:17071"}, 17071); got != topology.MeshNATPublic {
		t.Fatalf("expected public from peer observation matching local, got %s", got)
	}
	if got := classifyObserved(map[string]string{"a": "203.0.113.10:41000"}, lan, 17071); got != topology.MeshNATBehind {
		t.Fatalf("expected behind-NAT from a single NATed observation, got %s", got)
	}

	// 3. Stabilize NAT info preserves known endpoint when transient STUN probe returns 0 results.
	stabilized := stabilizeNATInfo(coneInfo, NATInfo{Type: topology.MeshNATUnknown, BehindNAT: true}, 0)
	if stabilized.Type != topology.MeshNATCone || stabilized.PublicEndpoint != coneInfo.PublicEndpoint {
		t.Fatalf("expected stabilizeNATInfo to preserve previous known NAT, got %+v", stabilized)
	}

	// 4. Disco AEAD roundtrip and tamper rejection.
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("GenerateNetworkKey: %v", err)
	}
	aead, err := newDiscoAEAD(pcrypto.DeriveBytes(key, "portrait:disco-v1"))
	if err != nil {
		t.Fatalf("newDiscoAEAD: %v", err)
	}
	svc := &Service{discoAEAD: aead}
	pkt, err := svc.sealDisco(discoMessage{Type: discoTypePing, TxID: "tx123", From: "0102030405060708"})
	if err != nil {
		t.Fatalf("sealDisco: %v", err)
	}
	decoded, err := svc.openDisco(pkt)
	if err != nil {
		t.Fatalf("openDisco: %v", err)
	}
	if decoded.Type != discoTypePing || decoded.TxID != "tx123" || decoded.From != "0102030405060708" {
		t.Fatalf("unexpected decoded disco: %+v", decoded)
	}
	// Flip a bit in ciphertext and verify AEAD rejects it.
	tampered := append([]byte(nil), pkt...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := svc.openDisco(tampered); err == nil {
		t.Fatalf("expected tampered disco packet to fail authentication")
	}

	// 5. Stateless relay MAC verification.
	macKey := pcrypto.DeriveBytes(key, "portrait:relay-mac-v1")
	header := make([]byte, 1+2*nodeIDRawLen)
	header[0] = pktRelayQUIC
	payload := []byte("quic-packet-bytes")
	mac1 := computeRelayMAC(macKey, header, payload)
	mac2 := computeRelayMAC(macKey, header, payload)
	if mac1 != mac2 {
		t.Fatalf("expected deterministic relay MAC")
	}
	macWrongPayload := computeRelayMAC(macKey, header, []byte("tampered"))
	if mac1 == macWrongPayload {
		t.Fatalf("expected different relay MAC for tampered payload")
	}
}

func TestSelectBestRelayPrefersReachablePeer(t *testing.T) {
	lanPeer := "aaaa1111aaaa1111"
	vpsFast := "bbbb2222bbbb2222"
	vpsSlow := "cccc3333cccc3333"
	target := "dddd4444dddd4444"

	candidates := []relayCandidate{
		{nodeID: lanPeer, addr: &net.UDPAddr{IP: net.IPv4(192, 168, 1, 10), Port: 28071}, hopRTT: 2 * time.Millisecond},
		{nodeID: vpsFast, addr: &net.UDPAddr{IP: net.IPv4(118, 178, 129, 104), Port: 28071}, hopRTT: 15 * time.Millisecond},
		{nodeID: vpsSlow, addr: &net.UDPAddr{IP: net.IPv4(23, 172, 40, 29), Port: 28071}, hopRTT: 300 * time.Millisecond},
	}
	telemetry := map[string]topology.NodeTelemetry{
		lanPeer: {
			NodeID:  lanPeer,
			Online:  true,
			NATType: string(topology.MeshNATSymmetric),
			PeerPaths: map[string]topology.PeerPath{
				target: {Mode: topology.MeshPathRelayed, RelayNodeID: vpsFast},
			},
		},
		vpsFast: {
			NodeID:  vpsFast,
			Online:  true,
			NATType: string(topology.MeshNATCone),
			PeerPaths: map[string]topology.PeerPath{
				target: {Mode: topology.MeshPathDirect},
			},
			PeerRTTMs: map[string]int64{target: 25},
		},
		vpsSlow: {
			NodeID:  vpsSlow,
			Online:  true,
			NATType: string(topology.MeshNATPublic),
			PeerPaths: map[string]topology.PeerPath{
				target: {Mode: topology.MeshPathDirect},
			},
			PeerRTTMs: map[string]int64{target: 250},
		},
	}

	gotID, _, ok := pickBestRelay(target, candidates, telemetry, nil)
	if !ok {
		t.Fatal("expected relay to be selected")
	}
	if gotID != vpsFast {
		t.Fatalf("pickBestRelay(%s) = %s, want %s (total 40ms direct to target over 2ms LAN peer)", target, gotID, vpsFast)
	}
}
