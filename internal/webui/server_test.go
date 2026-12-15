package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/files"
	"portrait/internal/screen"
	"portrait/internal/term"
	"portrait/internal/topology"
)

type mockController struct {
	mu     sync.Mutex
	key    []byte
	id     *pcrypto.NodeIdentity
	crdt   *topology.CRDT
	events int
}

func newMockController(t *testing.T) *mockController {
	t.Helper()
	key := bytes.Repeat([]byte{0x42}, pcrypto.NetworkKeySize)
	id, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		t.Fatalf("generate identity: %v", err)
	}
	hash, err := pcrypto.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	crdt := topology.NewCRDT(id)
	if _, err := crdt.PutConfig(topology.NetworkConfig{
		NetworkName:  "Test Network",
		PasswordHash: hash,
		UpdatedAt:    time.Now().Unix(),
	}); err != nil {
		t.Fatalf("put config: %v", err)
	}
	if _, err := crdt.PutNode(topology.Node{
		ID:        id.NodeID,
		Name:      "self",
		PublicKey: id.PublicKey,
		PosX:      40,
		PosY:      60,
	}); err != nil {
		t.Fatalf("put self node: %v", err)
	}
	if _, err := crdt.PutNode(topology.Node{ID: "peer-node", Name: "peer", PosX: 300, PosY: 60}); err != nil {
		t.Fatalf("put peer node: %v", err)
	}
	return &mockController{key: key, id: id, crdt: crdt}
}

func (m *mockController) VerifySession(token string) bool {
	return pcrypto.VerifySessionToken(m.key, m.crdt.GetConfig().PasswordHash, token)
}

func (m *mockController) NodeInfo() (string, string, string) {
	node, _ := m.crdt.GetNode(m.id.NodeID)
	return m.id.NodeID, node.Name, m.crdt.GetConfig().NetworkName
}

func (m *mockController) SelfID() string { return m.id.NodeID }

func (m *mockController) Snapshot() topology.Snapshot {
	tel := map[string]topology.NodeTelemetry{
		m.id.NodeID: {NodeID: m.id.NodeID, Online: true, TransportRunning: true},
	}
	return m.crdt.Snapshot(tel)
}

func (m *mockController) Login(password string) (string, error) {
	cfg := m.crdt.GetConfig()
	if !pcrypto.VerifyPassword(password, cfg.PasswordHash) {
		return "", ErrInvalidPassword
	}
	return pcrypto.IssueSessionToken(m.key, cfg.PasswordHash, sessionTTL)
}

func (m *mockController) ChangePassword(currentPassword, newPassword string) (string, error) {
	cfg := m.crdt.GetConfig()
	if !pcrypto.VerifyPassword(currentPassword, cfg.PasswordHash) {
		return "", ErrInvalidPassword
	}
	hash, err := pcrypto.HashPassword(newPassword)
	if err != nil {
		return "", err
	}
	cfg.PasswordHash = hash
	cfg.UpdatedAt = time.Now().Unix()
	if _, err := m.crdt.PutConfig(cfg); err != nil {
		return "", err
	}
	return pcrypto.IssueSessionToken(m.key, hash, sessionTTL)
}

func (m *mockController) OpenFiles(ctx context.Context, nodeID string, req files.Request) (net.Conn, error) {
	if nodeID != m.id.NodeID {
		return nil, errors.New("overlay: unknown target node " + nodeID)
	}
	session, err := files.Handler(nil)(ctx, mustJSON(req))
	if err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		session(server)
	}()
	return client, nil
}

func mustJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

func (m *mockController) OpenTerminal(context.Context, string, term.Request) (net.Conn, error) {
	return nil, errors.New("terminal unavailable in tests")
}

func (m *mockController) OpenScreen(context.Context, string, screen.Request) (net.Conn, error) {
	return nil, errors.New("screen unavailable in tests")
}

func (m *mockController) UpdateExcludedRanges(ranges []string) ([]string, error) {
	normalized, err := topology.NormalizeCIDRs(ranges)
	if err != nil {
		return nil, err
	}
	cfg := m.crdt.GetConfig()
	cfg.ExcludedRanges = &normalized
	cfg.UpdatedAt = time.Now().Unix()
	if _, err := m.crdt.PutConfig(cfg); err != nil {
		return nil, err
	}
	return normalized, nil
}

func (m *mockController) UpdateMeshCIDR(cidr string) (string, error) {
	normalized, err := topology.NormalizeMeshCIDR(cidr)
	if err != nil {
		return "", err
	}
	cfg := m.crdt.GetConfig()
	cfg.MeshCIDR = normalized
	cfg.UpdatedAt = time.Now().Unix()
	if _, err := m.crdt.PutConfig(cfg); err != nil {
		return "", err
	}
	return normalized, nil
}

func (m *mockController) UpdateListeners(uiAddr, meshAddr string, advertise []string) (topology.ListenerSettings, error) {
	return topology.ListenerSettings{
		UIAddr:    uiAddr,
		MeshAddr:  meshAddr,
		Advertise: append([]string(nil), advertise...),
	}, nil
}

func (m *mockController) JoinNetwork(token string) (bool, error) {
	if _, _, err := pcrypto.DecodeInviteToken(pcrypto.ExtractInviteToken(token)); err != nil {
		return false, err
	}
	return false, nil
}

func (m *mockController) TUNState() topology.TUNState {
	return topology.TUNState{Enabled: false, Active: false, Platform: "linux"}
}

func (m *mockController) SetTUNEnabled(enabled bool) (topology.TUNState, error) {
	return topology.TUNState{Enabled: enabled, Active: enabled, Device: "portrait0", Platform: "linux"}, nil
}

func (m *mockController) RenameNetwork(name string) (string, error) {
	cfg := m.crdt.GetConfig()
	cfg.NetworkName = name
	cfg.UpdatedAt = time.Now().Unix()
	if _, err := m.crdt.PutConfig(cfg); err != nil {
		return "", err
	}
	return name, nil
}

func (m *mockController) PutNode(node topology.Node) (topology.Node, error) {
	m.mu.Lock()
	m.events++
	m.mu.Unlock()
	if _, err := m.crdt.PutNode(node); err != nil {
		return topology.Node{}, err
	}
	return node, nil
}

func (m *mockController) PutNodePositions(positions map[string]topology.NodePosition) ([]topology.Node, error) {
	m.mu.Lock()
	m.events++
	m.mu.Unlock()
	updated := make([]topology.Node, 0, len(positions))
	for id, pos := range positions {
		node, ok := m.crdt.GetNode(id)
		if !ok {
			continue
		}
		node.PosX = pos.X
		node.PosY = pos.Y
		if _, err := m.crdt.PutNode(node); err != nil {
			return nil, err
		}
		updated = append(updated, node)
	}
	return updated, nil
}

func (m *mockController) DeleteNode(id string) error {
	m.crdt.DeleteNode(id)
	return nil
}

func (m *mockController) PutConnection(conn topology.Connection) (topology.Connection, error) {
	m.mu.Lock()
	m.events++
	m.mu.Unlock()
	if _, err := m.crdt.PutConnection(conn); err != nil {
		return topology.Connection{}, err
	}
	return conn, nil
}

func (m *mockController) DeleteConnection(id string) error {
	m.crdt.DeleteConnection(id)
	return nil
}

func (m *mockController) InviteToken(advertise string) (string, []string, error) {
	seeds := []string{"127.0.0.1:17071"}
	if advertise != "" {
		seeds = []string{advertise}
	}
	token, err := pcrypto.EncodeInviteToken(m.key, seeds)
	return token, seeds, err
}

func (m *mockController) RefreshMesh() error { return nil }

func newTestServer(t *testing.T) (*Server, *mockController, *httptest.Server) {
	t.Helper()
	ctrl := newMockController(t)
	srv, err := New(ctrl)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		if err := srv.Close(t.Context()); err != nil {
			t.Errorf("close server: %v", err)
		}
	})
	return srv, ctrl, ts
}

func requestJSON(t *testing.T, client *http.Client, method, url string, body any, mutate func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if mutate != nil {
		mutate(req)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	_ = resp.Body.Close()
	return resp, raw
}

func jsonClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode map %s: %v", string(raw), err)
	}
	return out
}

func login(t *testing.T, client *http.Client, baseURL string) string {
	t.Helper()
	resp, raw := requestJSON(t, client, http.MethodPost, baseURL+"/api/auth/login", map[string]string{
		"password": "correct horse battery staple",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d body = %s", resp.StatusCode, raw)
	}
	out := decodeMap(t, raw)
	token, _ := out["token"].(string)
	if token == "" {
		t.Fatalf("missing token in login response: %s", raw)
	}
	return token
}

func TestUnauthenticatedEndpointsReturn401(t *testing.T) {
	_, _, ts := newTestServer(t)
	client := jsonClient(t)
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/topology"},
		{http.MethodPost, "/api/connections"},
		{http.MethodGet, "/api/network/token"},
		{http.MethodPut, "/api/network"},
		{http.MethodPut, "/api/network/excluded-ranges"},
		{http.MethodPut, "/api/nodes/whatever"},
		{http.MethodDelete, "/api/connections/whatever"},
	}
	for _, tc := range cases {
		resp, raw := requestJSON(t, client, tc.method, ts.URL+tc.path, map[string]any{}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401 (body %s)", tc.method, tc.path, resp.StatusCode, raw)
			continue
		}
		if out := decodeMap(t, raw); out["error"] != "unauthorized" {
			t.Errorf("%s %s error = %v, want unauthorized", tc.method, tc.path, out["error"])
		}
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/events"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		t.Fatal("unauthenticated websocket dial unexpectedly succeeded")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("websocket response = %+v, want 401", resp)
	}

	resp, raw := requestJSON(t, client, http.MethodGet, ts.URL+"/api/auth/status", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth status status = %d body = %s", resp.StatusCode, raw)
	}
	if out := decodeMap(t, raw); out["authenticated"] != false {
		t.Fatalf("unauthenticated auth status = %v", out)
	}
}

func TestLoginAndFullCRUD(t *testing.T) {
	_, ctrl, ts := newTestServer(t)
	client := jsonClient(t)

	resp, raw := requestJSON(t, client, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{"password": "wrong"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d body = %s", resp.StatusCode, raw)
	}
	if out := decodeMap(t, raw); out["error"] != "invalid password" {
		t.Fatalf("wrong password error = %v", out["error"])
	}

	login(t, client, ts.URL)
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/auth/status", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth status = %d %s", resp.StatusCode, raw)
	}
	status := decodeMap(t, raw)
	if status["authenticated"] != true || status["nodeId"] != ctrl.id.NodeID || status["networkName"] != "Test Network" {
		t.Fatalf("unexpected auth status: %v", status)
	}

	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/network", map[string]string{
		"name": "Renamed Network",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename network = %d %s", resp.StatusCode, raw)
	}
	if out := decodeMap(t, raw); out["networkName"] != "Renamed Network" {
		t.Fatalf("rename network response = %v", out)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/auth/status", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth status after rename = %d %s", resp.StatusCode, raw)
	}
	if out := decodeMap(t, raw); out["networkName"] != "Renamed Network" {
		t.Fatalf("auth status after rename = %v", out)
	}
	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/network", map[string]string{
		"name": "   ",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty network name = %d %s", resp.StatusCode, raw)
	}

	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/network/excluded-ranges", map[string]any{
		"ranges": []string{" 198.18.0.0/15 ", "", "28.0.0.1/8", "fd00::1", "198.18.0.0/15"},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update excluded ranges = %d %s", resp.StatusCode, raw)
	}
	if got := fmt.Sprint(decodeMap(t, raw)["excludedRanges"]); got != "[198.18.0.0/15 28.0.0.0/8 fd00::1/128]" {
		t.Fatalf("update excluded ranges response = %s", got)
	}
	if cfg := ctrl.crdt.GetConfig(); cfg.ExcludedRanges == nil || len(*cfg.ExcludedRanges) != 3 {
		t.Fatalf("excluded ranges config = %+v", cfg.ExcludedRanges)
	}
	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/network/excluded-ranges", map[string]any{
		"ranges": []string{"not-a-cidr"},
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid excluded range = %d %s", resp.StatusCode, raw)
	}

	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/topology", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("topology = %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), ctrl.crdt.GetConfig().PasswordHash) {
		t.Fatalf("topology leaked password hash: %s", raw)
	}
	var snap topology.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode topology: %v", err)
	}
	if snap.Config.PasswordHash != "" {
		t.Fatalf("topology password hash = %q, want empty", snap.Config.PasswordHash)
	}

	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/nodes/"+ctrl.id.NodeID, map[string]any{
		"name": "renamed-node",
		"posX": 123.5,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update node = %d %s", resp.StatusCode, raw)
	}
	var node topology.Node
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatalf("decode node: %v", err)
	}
	if node.Name != "renamed-node" || node.PosX != 123.5 {
		t.Fatalf("node not updated: %+v", node)
	}

	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/nodes/positions", map[string]any{
		"positions": map[string]any{
			ctrl.id.NodeID: map[string]float64{"x": 40, "y": 60},
			"peer-node":    map[string]float64{"x": 508, "y": 60},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update node positions = %d %s", resp.StatusCode, raw)
	}
	var moved struct {
		Nodes []topology.Node `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &moved); err != nil {
		t.Fatalf("decode moved nodes: %v", err)
	}
	if len(moved.Nodes) != 2 {
		t.Fatalf("moved nodes = %d, want 2", len(moved.Nodes))
	}
	for _, node := range moved.Nodes {
		switch node.ID {
		case ctrl.id.NodeID:
			if node.PosX != 40 || node.PosY != 60 {
				t.Fatalf("self position = %v,%v", node.PosX, node.PosY)
			}
		case "peer-node":
			if node.PosX != 508 || node.PosY != 60 {
				t.Fatalf("peer position = %v,%v", node.PosX, node.PosY)
			}
		}
	}

	forward := map[string]any{
		"mode":         "forward",
		"listenNodeId": "peer-node",
		"listenAddr":   "0.0.0.0:8080",
		"targetNodeId": ctrl.id.NodeID,
		"targetAddr":   "127.0.0.1:8080",
		"enabled":      true,
	}
	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/connections", forward, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create connection = %d %s", resp.StatusCode, raw)
	}
	var conn topology.Connection
	if err := json.Unmarshal(raw, &conn); err != nil {
		t.Fatalf("decode connection: %v", err)
	}
	if !strings.HasPrefix(conn.ID, "conn-") || len(conn.ID) != len("conn-")+8 {
		t.Fatalf("connection id = %q", conn.ID)
	}

	clash := map[string]any{}
	for key, value := range forward {
		clash[key] = value
	}
	clash["listenAddr"] = "127.0.0.1:8080"
	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/connections", clash, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("overlapping listener = %d %s, want 400", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/connections", map[string]any{
		"mode":         "proxy",
		"listenNodeId": ctrl.id.NodeID,
		"listenAddr":   "127.0.0.1:10808",
		"targetNodeId": "missing-node",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown target node = %d %s, want 400", resp.StatusCode, raw)
	}

	forward["enabled"] = false
	forward["name"] = "disabled"
	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/connections/"+conn.ID, forward, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update connection = %d %s", resp.StatusCode, raw)
	}
	var updated topology.Connection
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode updated connection: %v", err)
	}
	if updated.ID != conn.ID || updated.Enabled || updated.Name != "disabled" {
		t.Fatalf("connection not updated: %+v", updated)
	}
	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/connections/conn-missing", forward, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("update missing connection = %d %s, want 404", resp.StatusCode, raw)
	}

	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/network/token?advertise=example.com", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("network token = %d %s", resp.StatusCode, raw)
	}
	tokenOut := decodeMap(t, raw)
	token, _ := tokenOut["token"].(string)
	if !strings.HasPrefix(token, pcrypto.InviteTokenPrefix) {
		t.Fatalf("invite token = %q", token)
	}
	if tokenOut["joinCommand"] != "portrait join "+token {
		t.Fatalf("join command = %v", tokenOut["joinCommand"])
	}
	seeds, _ := tokenOut["seeds"].([]any)
	if len(seeds) != 1 || seeds[0] != "example.com" {
		t.Fatalf("seeds = %v", tokenOut["seeds"])
	}

	resp, raw = requestJSON(t, client, http.MethodDelete, ts.URL+"/api/connections/"+conn.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete connection = %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodDelete, ts.URL+"/api/nodes/peer-node", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete node = %d %s", resp.StatusCode, raw)
	}
	if _, ok := ctrl.crdt.GetNode("peer-node"); ok {
		t.Fatal("peer node still present")
	}

	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/auth/password", map[string]string{
		"currentPassword": "wrong",
		"newPassword":     "new password",
	}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("password change with wrong current = %d %s", resp.StatusCode, raw)
	}

	// Capture the pre-change session, then change the password and verify that
	// the old token is rejected while the fresh one works.
	var oldCookie *http.Cookie
	for _, c := range client.Jar.Cookies(mustParseURL(t, ts.URL)) {
		if c.Name == sessionCookieName {
			oldCookie = c
		}
	}
	if oldCookie == nil {
		t.Fatal("missing session cookie before password change")
	}

	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/auth/password", map[string]string{
		"currentPassword": "correct horse battery staple",
		"newPassword":     "a much better password",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("password change = %d %s", resp.StatusCode, raw)
	}
	changeOut := decodeMap(t, raw)
	if changeOut["ok"] != true {
		t.Fatalf("password change response = %v", changeOut)
	}
	newToken, _ := changeOut["token"].(string)
	if newToken == "" || newToken == oldCookie.Value {
		t.Fatalf("new token = %q", newToken)
	}

	plainClient := &http.Client{Timeout: 5 * time.Second}
	resp, raw = requestJSON(t, plainClient, http.MethodGet, ts.URL+"/api/topology", nil, func(req *http.Request) {
		req.AddCookie(oldCookie)
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after password change = %d %s", resp.StatusCode, raw)
	}

	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/topology", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new session after password change = %d %s", resp.StatusCode, raw)
	}

	loginClient := jsonClient(t)
	resp, raw = requestJSON(t, loginClient, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{
		"password": "correct horse battery staple",
	}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password login = %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, loginClient, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{
		"password": "a much better password",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new password login = %d %s", resp.StatusCode, raw)
	}

	resp, raw = requestJSON(t, client, http.MethodPost, ts.URL+"/api/auth/logout", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout = %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/topology", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("request after logout = %d %s", resp.StatusCode, raw)
	}
}

func TestWebSocketSnapshotAndLiveEvents(t *testing.T) {
	srv, ctrl, ts := newTestServer(t)
	client := jsonClient(t)
	token := login(t, client, ts.URL)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/events?token=" + token
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	var initial struct {
		Type     string            `json:"type"`
		Snapshot topology.Snapshot `json:"snapshot"`
	}
	if err := conn.ReadJSON(&initial); err != nil {
		t.Fatalf("read initial snapshot: %v", err)
	}
	if initial.Type != "snapshot" {
		t.Fatalf("initial type = %q, want snapshot", initial.Type)
	}
	if initial.Snapshot.Config.PasswordHash != "" {
		t.Fatalf("websocket snapshot leaked password hash")
	}
	if initial.Snapshot.SelfID != ctrl.id.NodeID {
		t.Fatalf("snapshot self id = %q", initial.Snapshot.SelfID)
	}

	srv.NotifyTopology()
	var topologyMsg struct {
		Type     string            `json:"type"`
		Snapshot topology.Snapshot `json:"snapshot"`
	}
	if err := conn.ReadJSON(&topologyMsg); err != nil {
		t.Fatalf("read topology event: %v", err)
	}
	if topologyMsg.Type != "topology" {
		t.Fatalf("topology event type = %q", topologyMsg.Type)
	}
	if topologyMsg.Snapshot.Config.PasswordHash != "" {
		t.Fatalf("websocket topology event leaked password hash")
	}

	srv.NotifyTelemetry()
	var telemetryMsg struct {
		Type      string                            `json:"type"`
		Telemetry map[string]topology.NodeTelemetry `json:"telemetry"`
	}
	if err := conn.ReadJSON(&telemetryMsg); err != nil {
		t.Fatalf("read telemetry event: %v", err)
	}
	if telemetryMsg.Type != "telemetry" {
		t.Fatalf("telemetry event type = %q", telemetryMsg.Type)
	}
	if len(telemetryMsg.Telemetry) == 0 || !telemetryMsg.Telemetry[ctrl.id.NodeID].Online {
		t.Fatalf("telemetry = %+v", telemetryMsg.Telemetry)
	}
}

func TestSPAFallbackAndStaticAssets(t *testing.T) {
	_, _, ts := newTestServer(t)
	client := jsonClient(t)
	resp, raw := requestJSON(t, client, http.MethodGet, ts.URL+"/", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Portrait") {
		t.Fatalf("index = %d body %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/some/spa/route", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Portrait") {
		t.Fatalf("spa fallback = %d body %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/unknown", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown api = %d body %s, want 401", resp.StatusCode, raw)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	return parsed
}

func TestTerminalSocketRequiresAuthAndSameOrigin(t *testing.T) {
	_, _, ts := newTestServer(t)
	client := jsonClient(t)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/term?node=x"

	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated terminal: err=%v resp=%v", err, resp)
	}
	token := login(t, client, ts.URL)
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	header.Set("Origin", "https://evil.example")
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, header); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin terminal: err=%v resp=%v", err, resp)
	}
	header.Set("Origin", ts.URL)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("same-origin terminal: %v", err)
	}
	defer conn.Close()
	_, _, err = conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != 4000 {
		t.Fatalf("expected close 4000 with reason, got %v", err)
	}
}

func TestFilesEndpoints(t *testing.T) {
	_, ctrl, ts := newTestServer(t)
	client := jsonClient(t)
	login(t, client, ts.URL)
	dir := t.TempDir()
	base := ts.URL + "/api/nodes/" + ctrl.id.NodeID + "/files"

	resp, raw := requestJSON(t, client, http.MethodPost, base+"/op", map[string]string{"op": "mkdir", "path": dir + "/docs"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mkdir = %d %s", resp.StatusCode, raw)
	}
	body := strings.Repeat("hello mesh ", 1000)
	req, _ := http.NewRequest(http.MethodPost, base+"/upload?path="+url.QueryEscape(dir+"/docs/note.txt"), strings.NewReader(body))
	up, err := client.Do(req)
	if err != nil || up.StatusCode != http.StatusOK {
		t.Fatalf("upload: %v %v", err, up)
	}
	_ = up.Body.Close()
	resp, raw = requestJSON(t, client, http.MethodGet, base+"?path="+url.QueryEscape(dir+"/docs"), nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"name":"note.txt"`) {
		t.Fatalf("list = %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodPost, base+"/op", map[string]string{"op": "mkdir", "path": dir + "/empty"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mkdir empty = %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, base+"?path="+url.QueryEscape(dir+"/empty"), nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"entries":[]`) {
		t.Fatalf("empty list must include an entries array: %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, base+"/download?path="+url.QueryEscape(dir+"/docs/note.txt"), nil, nil)
	if resp.StatusCode != http.StatusOK || string(raw) != body || !strings.Contains(resp.Header.Get("Content-Disposition"), "note.txt") {
		t.Fatalf("download = %d len=%d", resp.StatusCode, len(raw))
	}
	resp, raw = requestJSON(t, client, http.MethodPost, base+"/op", map[string]string{"op": "write", "path": dir + "/x"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("write via op must be rejected: %d %s", resp.StatusCode, raw)
	}
	resp, raw = requestJSON(t, client, http.MethodGet, ts.URL+"/api/nodes/nope/files?path=/", nil, nil)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(raw), "unknown target node") {
		t.Fatalf("unknown node = %d %s", resp.StatusCode, raw)
	}
}

func TestUpdateMeshCIDREndpoint(t *testing.T) {
	_, _, ts := newTestServer(t)
	client := jsonClient(t)
	login(t, client, ts.URL)

	resp, raw := requestJSON(t, client, http.MethodPut, ts.URL+"/api/network/mesh-cidr", map[string]string{"meshCidr": "10.99.1.5/16"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid mesh-cidr = %d %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), `"meshCidr":"10.99.0.0/16"`) {
		t.Fatalf("expected canonicalized CIDR, got %s", raw)
	}

	resp, raw = requestJSON(t, client, http.MethodPut, ts.URL+"/api/network/mesh-cidr", map[string]string{"meshCidr": "127.0.0.0/8"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("reserved mesh-cidr should fail with 400, got %d %s", resp.StatusCode, raw)
	}
}

func TestUpdateListenersEndpoint(t *testing.T) {
	_, _, ts := newTestServer(t)
	client := jsonClient(t)
	login(t, client, ts.URL)

	resp, raw := requestJSON(t, client, http.MethodPut, ts.URL+"/api/local/listeners", map[string]any{
		"uiAddr":    "off",
		"meshAddr":  "0.0.0.0:27071",
		"advertise": []string{"203.0.113.10:27071"},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update listeners = %d %s", resp.StatusCode, raw)
	}
	var settings topology.ListenerSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("decode listener settings: %v", err)
	}
	if settings.UIAddr != "off" || settings.MeshAddr != "0.0.0.0:27071" {
		t.Fatalf("listener settings = %+v", settings)
	}
	if len(settings.Advertise) != 1 || settings.Advertise[0] != "203.0.113.10:27071" {
		t.Fatalf("listener advertise = %v", settings.Advertise)
	}
}

func TestServerRebindAndStopTCP(t *testing.T) {
	srv, _, _ := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	first := srv.ListenAddr()
	resp, err := http.Get("http://" + first + "/api/auth/status")
	if err != nil {
		t.Fatalf("request first listener: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first listener status = %d", resp.StatusCode)
	}

	_, firstPort, err := net.SplitHostPort(first)
	if err != nil {
		t.Fatalf("split first listener: %v", err)
	}
	samePortAddr := "127.0.0.1:" + firstPort
	samePortResult, err := srv.Rebind(ctx, samePortAddr)
	if err != nil {
		t.Fatalf("same-port Rebind: %v", err)
	}
	if samePortResult != samePortAddr {
		t.Fatalf("same-port rebind = %q, want %q", samePortResult, samePortAddr)
	}
	resp, err = http.Get("http://" + samePortAddr + "/api/auth/status")
	if err != nil {
		t.Fatalf("request same-port listener: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-port listener status = %d", resp.StatusCode)
	}

	second, err := srv.Rebind(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if second == first || second == samePortAddr || srv.ListenAddr() != second {
		t.Fatalf("rebound address = %q, current = %q, previous = %q", second, srv.ListenAddr(), first)
	}
	resp, err = http.Get("http://" + second + "/api/auth/status")
	if err != nil {
		t.Fatalf("request rebound listener: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebound listener status = %d", resp.StatusCode)
	}

	srv.StopTCP()
	if addr := srv.ListenAddr(); addr != "" {
		t.Fatalf("StopTCP left listener at %q", addr)
	}
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
