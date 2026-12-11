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
	// Concurrent conflicting update to the same port key at identical wall time.
	_, err = crdtA.PutPort(Port{ID: "p1", NodeID: idA.NodeID, Kind: PortPublicListener, Name: "from-a", ListenAddr: "0.0.0.0:8080"})
	if err != nil {
		t.Fatalf("PutPort A: %v", err)
	}
	_, err = crdtB.PutPort(Port{ID: "p1", NodeID: idA.NodeID, Kind: PortPublicListener, Name: "from-b", ListenAddr: "0.0.0.0:9090"})
	if err != nil {
		t.Fatalf("PutPort B: %v", err)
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

	portA, okA := crdtA.GetPort("p1")
	portB, okB := crdtB.GetPort("p1")
	if !okA || !okB {
		t.Fatalf("expected p1 on both replicas")
	}
	if portA.Name != portB.Name || portA.ListenAddr != portB.ListenAddr {
		t.Fatalf("replicas diverged: A=%+v B=%+v", portA, portB)
	}

	// Delete on B propagates and wins over older put.
	crdtB.nowFn = func() time.Time { return fixed.Add(time.Second) }
	delEntries := crdtB.DeletePort("p1")
	if _, err := crdtA.Merge(delEntries); err != nil {
		t.Fatalf("A merge delete: %v", err)
	}
	if _, ok := crdtA.GetPort("p1"); ok {
		t.Fatalf("expected p1 to be deleted on A")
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
