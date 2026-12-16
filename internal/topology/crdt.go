package topology

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	pcrypto "portrait/internal/crypto"
)

const (
	EntryKindConfig     = "config"
	EntryKindNode       = "node"
	EntryKindConnection = "conn"
	ConfigKey           = "net:config"
)

type HLC struct {
	WallMs  int64  `json:"w"`
	Logical uint32 `json:"l"`
	NodeID  string `json:"n"`
}

func (h HLC) Compare(other HLC) int {
	if h.WallMs < other.WallMs {
		return -1
	}
	if h.WallMs > other.WallMs {
		return 1
	}
	if h.Logical < other.Logical {
		return -1
	}
	if h.Logical > other.Logical {
		return 1
	}
	return strings.Compare(h.NodeID, other.NodeID)
}

func (h HLC) IsZero() bool {
	return h.WallMs == 0 && h.Logical == 0 && h.NodeID == ""
}

type CRDTEntry struct {
	Key          string          `json:"key"`
	Kind         string          `json:"kind"`
	Clock        HLC             `json:"clock"`
	Deleted      bool            `json:"deleted,omitempty"`
	Value        json.RawMessage `json:"value,omitempty"`
	AuthorID     string          `json:"authorId"`
	AuthorPubKey []byte          `json:"authorPubKey"`
	Signature    []byte          `json:"signature"`
}

func (e CRDTEntry) signingPayload() []byte {
	var buf bytes.Buffer
	writeField := func(b []byte) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(b)))
		buf.Write(lenBuf[:])
		buf.Write(b)
	}
	writeField([]byte("portrait-crdt-v1"))
	writeField([]byte(e.Key))
	writeField([]byte(e.Kind))
	var clockBuf [12]byte
	binary.BigEndian.PutUint64(clockBuf[0:8], uint64(e.Clock.WallMs))
	binary.BigEndian.PutUint32(clockBuf[8:12], e.Clock.Logical)
	writeField(clockBuf[:])
	writeField([]byte(e.Clock.NodeID))
	if e.Deleted {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}
	writeField(e.Value)
	writeField([]byte(e.AuthorID))
	return buf.Bytes()
}

func (e *CRDTEntry) Sign(id *pcrypto.NodeIdentity) {
	e.AuthorID = id.NodeID
	e.AuthorPubKey = append([]byte(nil), id.PublicKey...)
	e.Signature = pcrypto.SignData(id.PrivateKey, e.signingPayload())
}

func (e CRDTEntry) Verify() error {
	if e.Key == "" || e.Kind == "" || e.AuthorID == "" {
		return errors.New("crdt entry missing required metadata")
	}
	if len(e.AuthorPubKey) != ed25519.PublicKeySize {
		return errors.New("crdt entry invalid author public key")
	}
	if pcrypto.NodeIDFromPublicKey(ed25519.PublicKey(e.AuthorPubKey)) != e.AuthorID {
		return errors.New("crdt entry author id does not match public key")
	}
	if e.Clock.NodeID != e.AuthorID {
		return errors.New("crdt entry clock node id does not match author")
	}
	if !pcrypto.VerifySignature(ed25519.PublicKey(e.AuthorPubKey), e.signingPayload(), e.Signature) {
		return errors.New("crdt entry signature verification failed")
	}
	if !e.Deleted {
		if err := validateEntryPayload(e.Key, e.Kind, e.Value); err != nil {
			return err
		}
	}
	return nil
}

func validateEntryPayload(key, kind string, raw json.RawMessage) error {
	switch kind {
	case EntryKindPlugin:
		d, err := decodePluginDeployment(raw)
		if err != nil {
			return err
		}
		if key != "plugin:"+d.ID {
			return errors.New("plugin deployment key mismatch")
		}
		return d.Validate()
	case EntryKindConfig:
		if key != ConfigKey {
			return errors.New("invalid config entry key")
		}
		var cfg NetworkConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.MeshCIDR) != "" {
			if _, err := NormalizeMeshCIDR(cfg.MeshCIDR); err != nil {
				return err
			}
		}
		return nil
	case EntryKindNode:
		var node Node
		if err := json.Unmarshal(raw, &node); err != nil {
			return err
		}
		if node.ID == "" || key != NodeKey(node.ID) {
			return errors.New("node id mismatch with key")
		}
		if len(node.PublicKey) > 0 && pcrypto.NodeIDFromPublicKey(ed25519.PublicKey(node.PublicKey)) != node.ID {
			return errors.New("node public key does not match node id")
		}
		return node.ValidateTransports()
	case EntryKindConnection:
		var conn Connection
		if err := json.Unmarshal(raw, &conn); err != nil {
			return err
		}
		if key != ConnectionKey(conn.ID) {
			return errors.New("connection id mismatch with key")
		}
		return conn.Validate()
	default:
		return fmt.Errorf("unknown crdt entry kind: %s", kind)
	}
}

func NodeKey(id string) string       { return "node:" + id }
func ConnectionKey(id string) string { return "conn:" + id }

func knownEntryKind(kind string) bool {
	switch kind {
	case EntryKindConfig, EntryKindNode, EntryKindConnection, EntryKindPlugin:
		return true
	default:
		return false
	}
}

type CRDT struct {
	mu          sync.RWMutex
	identity    *pcrypto.NodeIdentity
	clock       HLC
	entries     map[string]CRDTEntry
	config      NetworkConfig
	nodes       map[string]Node
	connections map[string]Connection
	nowFn       func() time.Time
}

func NewCRDT(identity *pcrypto.NodeIdentity) *CRDT {
	return &CRDT{
		identity:    identity,
		clock:       HLC{NodeID: identity.NodeID},
		entries:     make(map[string]CRDTEntry),
		nodes:       make(map[string]Node),
		connections: make(map[string]Connection),
		nowFn:       time.Now,
	}
}

func (c *CRDT) nextClockLocked() HLC {
	nowMs := c.nowFn().UnixMilli()
	if nowMs > c.clock.WallMs {
		c.clock.WallMs = nowMs
		c.clock.Logical = 0
	} else {
		c.clock.Logical++
	}
	c.clock.NodeID = c.identity.NodeID
	return c.clock
}

func (c *CRDT) observeClockLocked(remote HLC) {
	nowMs := c.nowFn().UnixMilli()
	maxWall := nowMs
	if c.clock.WallMs > maxWall {
		maxWall = c.clock.WallMs
	}
	if remote.WallMs > maxWall {
		maxWall = remote.WallMs
	}
	switch {
	case maxWall == c.clock.WallMs && maxWall == remote.WallMs:
		if remote.Logical > c.clock.Logical {
			c.clock.Logical = remote.Logical + 1
		} else {
			c.clock.Logical++
		}
	case maxWall == c.clock.WallMs:
		c.clock.Logical++
	case maxWall == remote.WallMs:
		c.clock.WallMs = maxWall
		c.clock.Logical = remote.Logical + 1
	default:
		c.clock.WallMs = maxWall
		c.clock.Logical = 0
	}
	c.clock.NodeID = c.identity.NodeID
}

// LoadEntries restores persisted entries. Entries of kinds this version no
// longer knows are dropped.
func (c *CRDT) LoadEntries(entries []CRDTEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range entries {
		if !knownEntryKind(entry.Kind) {
			continue
		}
		if err := entry.Verify(); err != nil {
			return fmt.Errorf("load entry %s: %w", entry.Key, err)
		}
		c.applyLocked(entry)
	}
	return nil
}

func (c *CRDT) applyLocked(entry CRDTEntry) bool {
	c.observeClockLocked(entry.Clock)
	if existing, ok := c.entries[entry.Key]; ok {
		if entry.Clock.Compare(existing.Clock) <= 0 {
			return false
		}
	}
	c.entries[entry.Key] = entry
	c.materializeLocked(entry)
	return true
}

func (c *CRDT) materializeLocked(entry CRDTEntry) {
	switch entry.Kind {
	case EntryKindConfig:
		if entry.Deleted {
			c.config = NetworkConfig{}
			return
		}
		var cfg NetworkConfig
		if err := json.Unmarshal(entry.Value, &cfg); err == nil {
			c.config = cfg
		}
	case EntryKindNode:
		id := strings.TrimPrefix(entry.Key, "node:")
		if entry.Deleted {
			delete(c.nodes, id)
			return
		}
		var node Node
		if err := json.Unmarshal(entry.Value, &node); err == nil {
			c.nodes[node.ID] = node
		}
	case EntryKindConnection:
		id := strings.TrimPrefix(entry.Key, "conn:")
		if entry.Deleted {
			delete(c.connections, id)
			return
		}
		var conn Connection
		if err := json.Unmarshal(entry.Value, &conn); err == nil {
			c.connections[conn.ID] = conn
		}
	}
}

func (c *CRDT) Merge(entries []CRDTEntry) ([]CRDTEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	applied := make([]CRDTEntry, 0, len(entries))
	for _, entry := range entries {
		if err := entry.Verify(); err != nil {
			return applied, fmt.Errorf("invalid entry %s: %w", entry.Key, err)
		}
		if c.applyLocked(entry) {
			applied = append(applied, entry)
		}
	}
	return applied, nil
}

func (c *CRDT) putValue(key, kind string, value any) (CRDTEntry, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return CRDTEntry{}, err
	}
	if err := validateEntryPayload(key, kind, raw); err != nil {
		return CRDTEntry{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := CRDTEntry{
		Key:   key,
		Kind:  kind,
		Clock: c.nextClockLocked(),
		Value: raw,
	}
	entry.Sign(c.identity)
	c.entries[entry.Key] = entry
	c.materializeLocked(entry)
	return entry, nil
}

func (c *CRDT) deleteKey(key, kind string) CRDTEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := CRDTEntry{
		Key:     key,
		Kind:    kind,
		Clock:   c.nextClockLocked(),
		Deleted: true,
	}
	entry.Sign(c.identity)
	c.entries[entry.Key] = entry
	c.materializeLocked(entry)
	return entry
}

func (c *CRDT) PutConfig(cfg NetworkConfig) (CRDTEntry, error) {
	return c.putValue(ConfigKey, EntryKindConfig, cfg)
}

func (c *CRDT) PutNode(node Node) (CRDTEntry, error) {
	return c.putValue(NodeKey(node.ID), EntryKindNode, node)
}

func (c *CRDT) DeleteNode(nodeID string) []CRDTEntry {
	c.mu.Lock()
	var connIDs []string
	for _, conn := range c.connections {
		if conn.ListenNodeID == nodeID || conn.TargetNodeID == nodeID || slices.Contains(conn.ViaNodeIDs, nodeID) {
			connIDs = append(connIDs, conn.ID)
		}
	}
	c.mu.Unlock()

	deleted := make([]CRDTEntry, 0, 1+len(connIDs))
	for _, id := range connIDs {
		deleted = append(deleted, c.DeleteConnection(id))
	}
	deleted = append(deleted, c.deleteKey(NodeKey(nodeID), EntryKindNode))
	return deleted
}

func (c *CRDT) PutConnection(conn Connection) (CRDTEntry, error) {
	return c.putValue(ConnectionKey(conn.ID), EntryKindConnection, conn)
}

func (c *CRDT) DeleteConnection(id string) CRDTEntry {
	return c.deleteKey(ConnectionKey(id), EntryKindConnection)
}

func (c *CRDT) Digest() map[string]HLC {
	c.mu.RLock()
	defer c.mu.RUnlock()
	digest := make(map[string]HLC, len(c.entries))
	for key, entry := range c.entries {
		digest[key] = entry.Clock
	}
	return digest
}

func (c *CRDT) DiffDigest(remote map[string]HLC) (wantKeys []string, sendEntries []CRDTEntry) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for key, localEntry := range c.entries {
		remoteClock, ok := remote[key]
		if !ok || localEntry.Clock.Compare(remoteClock) > 0 {
			sendEntries = append(sendEntries, localEntry)
		}
	}
	for key, remoteClock := range remote {
		localEntry, ok := c.entries[key]
		if !ok || remoteClock.Compare(localEntry.Clock) > 0 {
			wantKeys = append(wantKeys, key)
		}
	}
	sort.Strings(wantKeys)
	sort.Slice(sendEntries, func(i, j int) bool {
		return sendEntries[i].Key < sendEntries[j].Key
	})
	return wantKeys, sendEntries
}

func (c *CRDT) EntriesByKeys(keys []string) []CRDTEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]CRDTEntry, 0, len(keys))
	for _, key := range keys {
		if entry, ok := c.entries[key]; ok {
			out = append(out, entry)
		}
	}
	return out
}

func (c *CRDT) AllEntries() []CRDTEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]CRDTEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key < out[j].Key
	})
	return out
}

func (c *CRDT) GetConfig() NetworkConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.config
}

func (c *CRDT) GetNode(id string) (Node, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	node, ok := c.nodes[id]
	return node, ok
}

func (c *CRDT) GetConnection(id string) (Connection, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	conn, ok := c.connections[id]
	return conn, ok
}

// Nodes returns the node records without copying and sorting the connection
// table. Like GetNode, callers treat referenced slices and maps as read-only.
func (c *CRDT) Nodes() []Node {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.nodesLocked()
}

func (c *CRDT) nodesLocked() []Node {
	nodes := make([]Node, 0, len(c.nodes))
	for _, node := range c.nodes {
		nodes = append(nodes, node)
	}
	return nodes
}

func (c *CRDT) Snapshot(telemetry map[string]NodeTelemetry) Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	nodes := c.nodesLocked()
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	connections := make([]Connection, 0, len(c.connections))
	for _, conn := range c.connections {
		connections = append(connections, conn)
	}
	sort.Slice(connections, func(i, j int) bool { return connections[i].ID < connections[j].ID })

	telCopy := make(map[string]NodeTelemetry, len(telemetry))
	for k, v := range telemetry {
		telCopy[k] = v
	}
	return Snapshot{
		Config:      c.config,
		Nodes:       nodes,
		Connections: connections,
		Telemetry:   telCopy,
		SelfID:      c.identity.NodeID,
	}
}
