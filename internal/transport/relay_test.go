package transport

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

// Keep the same QUIC session across direct loss, relay failure and recovery.
// Pin UDP to prevent a direct TCP session from masking a broken packet route.
func TestRelayFailover(t *testing.T) {
	for _, failure := range []string{"shutdown", "onward", "both"} {
		t.Run(failure, func(t *testing.T) {
			key, err := pcrypto.GenerateNetworkKey()
			if err != nil {
				t.Fatal(err)
			}
			r1 := newTestNode(t, "r1", key, nil)
			r2 := newTestNode(t, "r2", key, []string{r1.svc.ListenAddr()})
			a := newTestNode(t, "a", key, []string{r1.svc.ListenAddr()})
			b := newTestNode(t, "b", key, []string{r2.svc.ListenAddr()})
			nodes := []*testNode{a, b, r1, r2}
			waitForCondition(t, 8*time.Second, "all direct routes", func() bool {
				for _, node := range nodes {
					for _, other := range nodes {
						if node == other {
							continue
						}
						if _, _, ok := node.svc.magic.directAddrOf(other.id.NodeID, time.Now()); !ok {
							return false
						}
					}
				}
				for _, node := range nodes {
					node.svc.mu.RLock()
					settled := len(node.svc.dialing) == 0 && len(node.svc.seeding) == 0
					node.svc.mu.RUnlock()
					if !settled || len(node.svc.ConnectedPeers()) != 3 {
						return false
					}
				}
				return true
			})
			id := b.id.NodeID
			var clients []net.Conn
			for range 4 {
				client, err := a.svc.OpenStreamWithTransport(t.Context(), id, topology.MeshUDP)
				if err != nil {
					t.Fatal(err)
				}
				clients = append(clients, client)
				defer client.Close()
				var server net.Conn
				select {
				case incoming := <-b.svc.dataAcceptCh:
					server = incoming.conn
				case <-time.After(5 * time.Second):
					t.Fatal("relay stream did not arrive")
				}
				defer server.Close()
				go io.Copy(server, server)
			}
			original := a.svc.sessionFor(sessionKey{id, topology.MeshUDP})
			exchange := func() {
				t.Helper()
				var wg sync.WaitGroup
				for _, client := range clients {
					wg.Go(func() {
						_ = client.SetDeadline(time.Now().Add(8 * time.Second))
						buf := make([]byte, 32<<10)
						rand.Read(buf)
						reply := make([]byte, len(buf))
						if _, err := client.Write(buf); err != nil {
							t.Error(err)
							return
						}
						if _, err := io.ReadFull(client, reply); err != nil || !bytes.Equal(reply, buf) {
							t.Errorf("relay echo failed: %v", err)
						}
					})
				}
				wg.Wait()
				if t.Failed() {
					t.FailNow()
				}
			}
			exchange()
			a.svc.SetBlockDirectPeer(id, true)
			b.svc.SetBlockDirectPeer(a.id.NodeID, true)
			exchange()
			status := func() topology.MeshPeerStatus { return a.svc.magic.peerStatus(id, true, 1, time.Now()) }
			primary, backup := r1, r2
			if status().RelayNodeID == r2.id.NodeID {
				primary, backup = r2, r1
			}
			if status().RelayNodeID != primary.id.NodeID {
				t.Fatal("no primary relay")
			}
			want := backup
			switch failure {
			case "shutdown":
				_ = primary.svc.Close()
			case "both":
				for _, relay := range []*testNode{primary, backup} {
					relay.svc.SetBlockDirectPeer(id, true)
					b.svc.SetBlockDirectPeer(relay.id.NodeID, true)
				}
				waitForCondition(t, 5*time.Second, "both relays reported unavailable", func() bool {
					mesh := a.svc.magic
					mesh.mu.RLock()
					defer mesh.mu.RUnlock()
					failures := mesh.routes[id].relayFailures
					return failures[primary.id.NodeID].reported && failures[backup.id.NodeID].reported
				})
				primary.svc.SetBlockDirectPeer(id, false)
				b.svc.SetBlockDirectPeer(primary.id.NodeID, false)
				want = primary
			case "onward":
				// The backup may still be cooling down from an earlier stall.
				// A fresh failure must not send us straight back to the primary.
				m := a.svc.magic
				m.mu.Lock()
				m.routes[id].penalizeRelay(backup.id.NodeID, time.Now(), false)
				m.mu.Unlock()
				// Keep the first hop healthy but remove its path to the destination.
				primary.svc.SetBlockDirectPeer(id, true)
				b.svc.SetBlockDirectPeer(primary.id.NodeID, true)
			}
			exchange()
			waitForCondition(t, 5*time.Second, "working relay", func() bool { return status().RelayNodeID == want.id.NodeID })
			a.svc.SetBlockDirectPeer(id, false)
			b.svc.SetBlockDirectPeer(a.id.NodeID, false)
			waitForCondition(t, 5*time.Second, "direct upgrade", func() bool { return status().Mode == topology.MeshPathDirect })
			exchange()
			if a.svc.sessionFor(sessionKey{id, topology.MeshUDP}) != original {
				t.Fatal("relay failover replaced the QUIC session")
			}
		})
	}
}

func TestRelayMissPenalizesCurrentHopWithoutDropping(t *testing.T) {
	now := time.Now()
	current := &peerRoute{relayID: "backup", relayAddr: &net.UDPAddr{Port: 42}}
	other := &peerRoute{relayID: "backup", relayAddr: &net.UDPAddr{Port: 42}}
	m := &magicConn{routes: map[string]*peerRoute{"dst": current, "other": other}}
	m.rejectRelay("dst", "primary", now)
	if current.relayAddr == nil || current.relayID != "backup" {
		t.Fatal("late report invalidated the replacement relay")
	}
	m.rejectRelay("dst", "backup", now)
	if current.relayAddr == nil || current.relayID != "backup" {
		t.Fatal("miss report dropped a healthy first hop")
	}
	if failure := current.relayFailures["backup"]; !failure.reported || !failure.active(now) {
		t.Fatal("miss report did not cool down the onward path")
	}
	if other.relayAddr == nil || other.relayID != "backup" {
		t.Fatal("report affected an unrelated destination")
	}
}

func TestRelayRankingStability(t *testing.T) {
	candidates := []relayCandidate{
		{nodeID: "current", addr: &net.UDPAddr{Port: 1}, hopRTT: 30 * time.Millisecond, current: true},
		{nodeID: "other", addr: &net.UDPAddr{Port: 2}, hopRTT: 27 * time.Millisecond},
	}
	other := topology.NodeTelemetry{
		Online:       true,
		LastSeenUnix: time.Now().Add(-time.Minute).Unix(),
		PeerPaths:    map[string]topology.PeerPath{"dst": {Mode: topology.MeshPathDirect}},
	}
	tel := map[string]topology.NodeTelemetry{"other": other}
	check := func(want string) {
		t.Helper()
		got, _, ok := pickBestRelay("dst", candidates, tel, nil)
		if !ok || got != want {
			t.Fatalf("relay %s want %s", got, want)
		}
	}
	check("current")
	other.LastSeenUnix = time.Now().Unix()
	other.PeerPaths["dst"] = topology.PeerPath{Mode: topology.MeshPathDirect, Transport: "tcp"}
	tel["other"] = other
	check("current")
	candidates[0].lossy = true
	check("other")
	candidates[0].lossy = false
	candidates[1].hopRTT = 4 * time.Millisecond
	check("other")
}
