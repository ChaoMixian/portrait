package app

import (
	"net"
	"testing"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

func TestMeshAutoAddrsMatchesListener(t *testing.T) {
	t.Run("loopback advertises nothing", func(t *testing.T) {
		if got := MeshAutoAddrs("127.0.0.1:17071", 17071); len(got) != 0 {
			t.Fatalf("loopback listener advertised %v", got)
		}
	})

	t.Run("specific address advertises itself", func(t *testing.T) {
		got := MeshAutoAddrs("192.0.2.10:17071", 17071)
		if len(got) != 1 || got[0] != "192.0.2.10:17071" {
			t.Fatalf("unexpected advertised addresses: %v", got)
		}
	})

	t.Run("IPv4 wildcard excludes IPv6", func(t *testing.T) {
		for _, addr := range MeshAutoAddrs("0.0.0.0:17071", 17071) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatalf("invalid address %q: %v", addr, err)
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.To4() == nil {
				t.Fatalf("IPv4 listener advertised non-IPv4 address %q", addr)
			}
		}
	})

	t.Run("dual-stack wildcard prefers IPv4", func(t *testing.T) {
		for _, addr := range MeshAutoAddrs("[::]:17071", 17071) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatalf("invalid address %q: %v", addr, err)
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.To4() == nil {
				t.Fatalf("dual-stack listener advertised non-IPv4 address %q", addr)
			}
		}
	})
}

func TestInviteSeedsPreferJoinSeedBeforeLocalInterfaceScan(t *testing.T) {
	identity, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("generate identity: %v", err)
	}
	crdt := topology.NewCRDT(identity)
	if _, err := crdt.PutNode(topology.Node{ID: identity.NodeID, Name: "joiner"}); err != nil {
		t.Fatalf("put node: %v", err)
	}
	app := &App{
		crdt:           crdt,
		identity:       identity,
		localSeeds:     []string{"203.0.113.10:27071"},
		meshListenAddr: "[::]:27071",
		opts:           Options{MeshAddr: "0.0.0.0:27071"},
	}

	got := app.inviteSeeds("")
	if len(got) != 1 || got[0] != "203.0.113.10:27071" {
		t.Fatalf("invite seeds = %v, want the reachable join seed", got)
	}
}
