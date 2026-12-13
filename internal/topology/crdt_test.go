package topology

import (
	"testing"
	"time"

	pcrypto "portrait/internal/crypto"
)

func TestCRDTConvergenceAndAntiEntropy(t *testing.T) {
	idA, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("gen idA: %v", err)
	}
	idB, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("gen idB: %v", err)
	}
	crdtA := NewCRDT(idA)
	crdtB := NewCRDT(idB)

	fixed := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	crdtA.nowFn = func() time.Time { return fixed }
	crdtB.nowFn = func() time.Time { return fixed }

	_, err = crdtA.PutNode(Node{ID: idA.NodeID, Name: "node-a", PublicKey: idA.PublicKey})
	if err != nil {
		t.Fatalf("PutNode A: %v", err)
	}
	_, err = crdtB.PutNode(Node{ID: idB.NodeID, Name: "node-b", PublicKey: idB.PublicKey})
	if err != nil {
		t.Fatalf("PutNode B: %v", err)
	}
	// Concurrent conflicting update to the same connection key at identical wall time.
	_, err = crdtA.PutConnection(testConnection("c1", idA.NodeID, idB.NodeID, "from-a", "0.0.0.0:8080"))
	if err != nil {
		t.Fatalf("PutConnection A: %v", err)
	}
	_, err = crdtB.PutConnection(testConnection("c1", idA.NodeID, idB.NodeID, "from-b", "0.0.0.0:9090"))
	if err != nil {
		t.Fatalf("PutConnection B: %v", err)
	}

	// Anti-entropy digest sync A <-> B in both directions.
	wantA, sendFromA := crdtA.DiffDigest(crdtB.Digest())
	if _, err := crdtB.Merge(sendFromA); err != nil {
		t.Fatalf("B merge from A: %v", err)
	}
	if _, err := crdtA.Merge(crdtB.EntriesByKeys(wantA)); err != nil {
		t.Fatalf("A merge wanted from B: %v", err)
	}
	wantB, sendFromB := crdtB.DiffDigest(crdtA.Digest())
	if _, err := crdtA.Merge(sendFromB); err != nil {
		t.Fatalf("A merge from B: %v", err)
	}
	if _, err := crdtB.Merge(crdtA.EntriesByKeys(wantB)); err != nil {
		t.Fatalf("B merge wanted from A: %v", err)
	}

	connA, okA := crdtA.GetConnection("c1")
	connB, okB := crdtB.GetConnection("c1")
	if !okA || !okB {
		t.Fatalf("expected c1 on both replicas")
	}
	if connA.Name != connB.Name || connA.ListenAddr != connB.ListenAddr {
		t.Fatalf("replicas diverged: A=%+v B=%+v", connA, connB)
	}

	// Delete on B propagates and wins over older put.
	crdtB.nowFn = func() time.Time { return fixed.Add(time.Second) }
	delEntry := crdtB.DeleteConnection("c1")
	if _, err := crdtA.Merge([]CRDTEntry{delEntry}); err != nil {
		t.Fatalf("A merge delete: %v", err)
	}
	if _, ok := crdtA.GetConnection("c1"); ok {
		t.Fatalf("expected c1 to be deleted on A")
	}
}

func TestCRDTRejectsForgedSignature(t *testing.T) {
	idA, _ := pcrypto.GenerateNodeIdentity()
	idB, _ := pcrypto.GenerateNodeIdentity()
	crdtA := NewCRDT(idA)
	crdtB := NewCRDT(idB)

	entry, err := crdtA.PutNode(Node{ID: idA.NodeID, Name: "legit", PublicKey: idA.PublicKey})
	if err != nil {
		t.Fatalf("PutNode: %v", err)
	}
	// Tamper with signature.
	entry.Signature[0] ^= 0xff
	if _, err := crdtB.Merge([]CRDTEntry{entry}); err == nil {
		t.Fatalf("expected forged signature to be rejected")
	}
}

func testConnection(id, listenNodeID, targetNodeID, name, listenAddr string) Connection {
	return Connection{
		ID:           id,
		Name:         name,
		Mode:         ConnectionForward,
		ListenNodeID: listenNodeID,
		ListenAddr:   listenAddr,
		TargetNodeID: targetNodeID,
		TargetAddr:   "127.0.0.1:80",
		Enabled:      true,
	}
}

func TestCRDTDeleteNodeRemovesItsConnections(t *testing.T) {
	idA, _ := pcrypto.GenerateNodeIdentity()
	idB, _ := pcrypto.GenerateNodeIdentity()
	idC, _ := pcrypto.GenerateNodeIdentity()
	crdt := NewCRDT(idA)
	keep := testConnection("keep", idA.NodeID, idB.NodeID, "keep", "127.0.0.1:1")
	relayed := testConnection("relayed", idA.NodeID, idB.NodeID, "relayed", "127.0.0.1:2")
	relayed.ViaNodeIDs = []string{idC.NodeID}
	target := testConnection("target", idA.NodeID, idC.NodeID, "target", "127.0.0.1:3")
	for _, conn := range []Connection{keep, relayed, target} {
		if _, err := crdt.PutConnection(conn); err != nil {
			t.Fatalf("PutConnection %s: %v", conn.ID, err)
		}
	}
	crdt.DeleteNode(idC.NodeID)
	snap := crdt.Snapshot(nil)
	if len(snap.Connections) != 1 || snap.Connections[0].ID != "keep" {
		t.Fatalf("connections = %+v, want only keep", snap.Connections)
	}
}

func TestCRDTLoadDropsUnknownKinds(t *testing.T) {
	id, _ := pcrypto.GenerateNodeIdentity()
	entry := CRDTEntry{Key: "widget:w1", Kind: "widget", Clock: HLC{WallMs: 1, NodeID: id.NodeID}, Value: []byte(`{}`)}
	entry.Sign(id)
	crdt := NewCRDT(id)
	if err := crdt.LoadEntries([]CRDTEntry{entry}); err != nil {
		t.Fatalf("LoadEntries: %v", err)
	}
	if len(crdt.AllEntries()) != 0 {
		t.Fatalf("unknown kind was kept")
	}
}

func TestConnectionValidate(t *testing.T) {
	forward := testConnection("c", "a", "b", "", "0.0.0.0:80")
	proxy := Connection{ID: "p", Mode: ConnectionProxy, ListenNodeID: "a", ListenAddr: "127.0.0.1:1080", TargetNodeID: "b"}
	cases := []struct {
		name string
		conn Connection
		ok   bool
	}{
		{"forward", forward, true},
		{"proxy", proxy, true},
		{"forward without target", func() Connection { c := forward; c.TargetAddr = ""; return c }(), false},
		{"proxy with target", func() Connection { c := proxy; c.TargetAddr = "127.0.0.1:1"; return c }(), false},
		{"bad listen", func() Connection { c := forward; c.ListenAddr = "80"; return c }(), false},
		{"bad mode", func() Connection { c := forward; c.Mode = "tunnel"; return c }(), false},
		{"hop is endpoint", func() Connection { c := forward; c.ViaNodeIDs = []string{"b"}; return c }(), false},
	}
	for _, tc := range cases {
		if err := tc.conn.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}
