package store

import (
	"bytes"
	"testing"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

func TestStorePersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := st.LoadLocalState(); err != ErrNotInitialized {
		t.Fatalf("expected ErrNotInitialized, got %v", err)
	}

	id, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("gen id: %v", err)
	}
	key, err := pcrypto.GenerateNetworkKey()
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	ls := LocalState{
		Identity:   *id,
		NetworkKey: key,
		NodeName:   "alpha",
		MeshAddr:   "0.0.0.0:17071",
		UIAddr:     "127.0.0.1:17070",
		Advertise:  []string{"1.2.3.4:17071"},
	}
	if err := st.SaveLocalState(ls); err != nil {
		t.Fatalf("SaveLocalState: %v", err)
	}

	crdt := topology.NewCRDT(id)
	entry, err := crdt.PutNode(topology.Node{ID: id.NodeID, Name: "alpha", PublicKey: id.PublicKey})
	if err != nil {
		t.Fatalf("PutNode: %v", err)
	}
	if err := st.PutEntries([]topology.CRDTEntry{entry}); err != nil {
		t.Fatalf("PutEntries: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer reopened.Close()

	gotState, err := reopened.LoadLocalState()
	if err != nil {
		t.Fatalf("LoadLocalState: %v", err)
	}
	if gotState.Identity.NodeID != id.NodeID || !bytes.Equal(gotState.NetworkKey, key) {
		t.Fatalf("local state mismatch: %+v", gotState)
	}
	entries, err := reopened.LoadEntries()
	if err != nil {
		t.Fatalf("LoadEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].Key != topology.NodeKey(id.NodeID) {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}
