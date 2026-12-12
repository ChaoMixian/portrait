package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"go.etcd.io/bbolt"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

var (
	bucketMeta = []byte("meta")
	bucketCRDT = []byte("crdt")
	keyLocal   = []byte("local_state")

	ErrNotInitialized = errors.New("portrait store not initialized")
)

type LocalState struct {
	Identity   pcrypto.NodeIdentity `json:"identity"`
	NetworkKey []byte               `json:"networkKey"`
	Seeds      []string             `json:"seeds,omitempty"`
	NodeName   string               `json:"nodeName"`
	MeshAddr   string               `json:"meshAddr"`
	UIAddr     string               `json:"uiAddr"`
	Advertise  []string             `json:"advertise,omitempty"`
	IsNAT      bool                 `json:"isNat"`
	NATSource  string               `json:"natSource,omitempty"`
	// Joined marks a node that entered an existing network. Such a node must
	// never bootstrap network-wide config (e.g. the WebUI password).
	Joined bool `json:"joined,omitempty"`
	// TUNEnabled stores the user's local TUN preference on this machine. Nil
	// means use the default (enabled unless --no-tun is passed).
	TUNEnabled *bool `json:"tunEnabled,omitempty"`
}

type Store struct {
	db *bbolt.DB
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "portrait.db")
	db, err := bbolt.Open(dbPath, 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bbolt: %w", err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists(bucketMeta); err != nil {
			return err
		}
		if _, err := tx.CreateBucketIfNotExists(bucketCRDT); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) SaveLocalState(state LocalState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketMeta).Put(keyLocal, raw)
	})
}

func (s *Store) LoadLocalState() (*LocalState, error) {
	var state LocalState
	err := s.db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket(bucketMeta).Get(keyLocal)
		if raw == nil {
			return ErrNotInitialized
		}
		return json.Unmarshal(raw, &state)
	})
	if err != nil {
		return nil, err
	}
	return &state, nil
}

func (s *Store) PutEntries(entries []topology.CRDTEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		bkt := tx.Bucket(bucketCRDT)
		for _, entry := range entries {
			raw, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			if err := bkt.Put([]byte(entry.Key), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) LoadEntries() ([]topology.CRDTEntry, error) {
	entries := make([]topology.CRDTEntry, 0)
	err := s.db.View(func(tx *bbolt.Tx) error {
		bkt := tx.Bucket(bucketCRDT)
		return bkt.ForEach(func(_, val []byte) error {
			var entry topology.CRDTEntry
			if err := json.Unmarshal(val, &entry); err != nil {
				return err
			}
			entries = append(entries, entry)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// ClearEntries removes all persisted CRDT entries (used when switching to a
// different mesh network).
func (s *Store) ClearEntries() error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		if err := tx.DeleteBucket(bucketCRDT); err != nil && !errors.Is(err, bbolt.ErrBucketNotFound) {
			return err
		}
		_, err := tx.CreateBucket(bucketCRDT)
		return err
	})
}
