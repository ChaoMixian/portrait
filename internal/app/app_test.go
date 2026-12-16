package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"portrait/internal/topology"
)

var (
	freePortMu       sync.Mutex
	freePortReserved = make(map[int]struct{})
)

func freePort(t *testing.T) int {
	t.Helper()
	freePortMu.Lock()
	defer freePortMu.Unlock()
	for attempt := 0; attempt < 1000; attempt++ {
		port := 20000 + attempt*8
		free := true
		for offset := 0; offset < 8; offset++ {
			if _, exists := freePortReserved[port+offset]; exists {
				free = false
				break
			}
			addr := net.JoinHostPort("0.0.0.0", fmt.Sprint(port+offset))
			tcp, tcpErr := net.Listen("tcp", addr)
			if tcpErr != nil {
				free = false
				break
			}
			udp, udpErr := net.ListenPacket("udp", addr)
			if udpErr != nil {
				_ = tcp.Close()
				free = false
				break
			}
			_ = udp.Close()
			_ = tcp.Close()
		}
		if free {
			for offset := 0; offset < 8; offset++ {
				freePortReserved[port+offset] = struct{}{}
			}
			return port
		}
	}
	t.Fatal("no free data-port window")
	return 0
}

func apiRequest(t *testing.T, client *http.Client, method, url string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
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
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, raw
}

func waitForHTTPBody(t *testing.T, url, want string, timeout time.Duration) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(timeout)
	var lastErr error
	var lastBody string
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			raw, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr == nil {
				lastBody = string(raw)
				if resp.StatusCode == http.StatusOK && lastBody == want {
					return
				}
			}
			lastErr = readErr
		} else {
			lastErr = err
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %q from %s (lastBody=%q, lastErr=%v)", want, url, lastBody, lastErr)
}

func TestAppEndToEndDirectForwardAuthAndNATRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "portrait-e2e-direct-ok")
	}))
	defer backend.Close()
	backendAddr := strings.TrimPrefix(backend.URL, "http://")

	dirA := t.TempDir()
	appA, infoA, err := Start(ctx, Options{
		DataDir:   dirA,
		NodeName:  "vps-a",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		Advertise: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	defer appA.Close()

	if infoA.InitialPassword == "" || infoA.InviteToken == "" {
		t.Fatalf("expected initial password and invite token on bootstrap, got %+v", infoA)
	}
	if !infoA.NetworkCreated || infoA.NetworkJoined {
		t.Fatalf("first node should create the network, got %+v", infoA)
	}

	dirB := t.TempDir()
	appB, infoB, err := Start(ctx, Options{
		DataDir:   dirB,
		NodeName:  "edge-b",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		Advertise: []string{"127.0.0.1"},
		JoinToken: infoA.InviteToken,
	})
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}
	defer appB.Close()
	if !infoB.NetworkJoined || infoB.NetworkCreated {
		t.Fatalf("second node should join the network, got %+v", infoB)
	}

	// Wait for CRDT convergence (nodes + synced WebUI password hash).
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if len(appA.Snapshot().Nodes) >= 2 && len(appB.Snapshot().Nodes) >= 2 && appB.crdt.GetConfig().PasswordHash != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(appA.Snapshot().Nodes) < 2 || len(appB.Snapshot().Nodes) < 2 {
		t.Fatalf("nodes did not converge: A=%d B=%d", len(appA.Snapshot().Nodes), len(appB.Snapshot().Nodes))
	}

	// Mandatory auth check on both nodes.
	baseA := "http://" + appA.UIListenAddr()
	baseB := "http://" + appB.UIListenAddr()

	unauthClient := &http.Client{Timeout: 3 * time.Second}
	for _, base := range []string{baseA, baseB} {
		resp, _ := apiRequest(t, unauthClient, http.MethodGet, base+"/api/topology", nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s/api/topology unauthenticated = %d, want 401", base, resp.StatusCode)
		}
	}

	jarA, _ := cookiejar.New(nil)
	clientA := &http.Client{Jar: jarA, Timeout: 5 * time.Second}
	resp, raw := apiRequest(t, clientA, http.MethodPost, baseA+"/api/auth/login", map[string]string{"password": infoA.InitialPassword})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login A failed: %d %s", resp.StatusCode, raw)
	}

	jarB, _ := cookiejar.New(nil)
	clientB := &http.Client{Jar: jarB, Timeout: 5 * time.Second}
	resp, raw = apiRequest(t, clientB, http.MethodPost, baseB+"/api/auth/login", map[string]string{"password": infoA.InitialPassword})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login B with synced password failed: %d %s", resp.StatusCode, raw)
	}

	resp, raw = apiRequest(t, clientA, http.MethodPut, baseA+"/api/network", map[string]string{
		"name": "Studio Mesh",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename network failed: %d %s", resp.StatusCode, raw)
	}
	deadline = time.Now().Add(5 * time.Second)
	renamed := false
	for time.Now().Before(deadline) {
		resp, raw = apiRequest(t, clientB, http.MethodGet, baseB+"/api/auth/status", nil)
		if resp.StatusCode == http.StatusOK && strings.Contains(string(raw), `"networkName":"Studio Mesh"`) {
			renamed = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !renamed {
		t.Fatalf("network rename did not sync to peer: %s", raw)
	}

	// Forward B's backend to a listener on A via the WebUI API.
	pubPort := freePort(t)
	resp, raw = apiRequest(t, clientA, http.MethodPost, baseA+"/api/connections", topology.Connection{
		Name:          "HTTP Forward",
		MeshTransport: topology.MeshTCP,
		Mode:          topology.ConnectionForward,
		ListenNodeID:  infoA.NodeID,
		ListenAddr:    fmt.Sprintf("127.0.0.1:%d", pubPort),
		TargetNodeID:  infoB.NodeID,
		TargetAddr:    backendAddr,
		Enabled:       true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create connection failed: %d %s", resp.StatusCode, raw)
	}

	waitForHTTPBody(t, fmt.Sprintf("http://127.0.0.1:%d/", pubPort), "portrait-e2e-direct-ok", 10*time.Second)

	// Join a NAT node C, confirm NAT invite token falls back to reachable peer seeds,
	// and verify restarting C without --nat preserves IsNAT=true.
	dirC := t.TempDir()
	appC, infoC, err := Start(ctx, Options{
		DataDir:   dirC,
		NodeName:  "nat-c",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		IsNAT:     true,
		JoinToken: infoA.InviteToken,
	})
	if err != nil {
		t.Fatalf("Start C: %v", err)
	}
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if len(appC.Snapshot().Nodes) >= 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	tokC, seedsC, err := appC.InviteToken("")
	if err != nil || tokC == "" || len(seedsC) == 0 {
		t.Fatalf("NAT node invite token should include reachable peer seeds: tok=%q seeds=%v err=%v", tokC, seedsC, err)
	}
	resp, raw = apiRequest(t, clientA, http.MethodPut, baseA+"/api/nodes/"+infoC.NodeID, map[string]any{
		"meshTransport": "tcp", "peerTransports": map[string]string{infoB.NodeID: "udp"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("protocol update: %d %s", resp.StatusCode, raw)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, _ := appC.crdt.GetNode(infoC.NodeID)
		if n.MeshTransport == topology.MeshTCP && appC.Snapshot().Mesh.Peers[infoA.NodeID].Transport == "tcp" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if appC.Snapshot().Mesh.Peers[infoA.NodeID].Transport != "tcp" {
		t.Fatal("remote protocol setting failed")
	}
	if err := appC.Close(); err != nil {
		t.Fatalf("Close C: %v", err)
	}

	restartedC, restartedInfoC, err := Start(ctx, Options{
		DataDir:   dirC,
		JoinToken: infoA.InviteToken,
	})
	if err != nil {
		t.Fatalf("Rejoin C: %v", err)
	}
	defer restartedC.Close()
	if restartedInfoC.NodeID != infoC.NodeID {
		t.Fatalf("NodeID changed after restart: %s != %s", restartedInfoC.NodeID, infoC.NodeID)
	}
	nodeC, ok := restartedC.crdt.GetNode(infoC.NodeID)
	if nodeC.MeshTransport != topology.MeshTCP || nodeC.PeerTransports[infoB.NodeID] != topology.MeshUDP {
		t.Fatal("mesh protocol settings lost after restart")
	}
	if !ok || !nodeC.IsNAT {
		t.Fatalf("expected IsNAT=true to persist across restart, got %+v", nodeC)
	}
}

func TestAppEndToEndNATServiceThroughRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "portrait-e2e-nat-relay-ok")
	}))
	defer backend.Close()
	backendAddr := strings.TrimPrefix(backend.URL, "http://")

	appA, infoA, err := Start(ctx, Options{
		DataDir:   t.TempDir(),
		NodeName:  "public-vps",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		Advertise: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	defer appA.Close()

	appB, infoB, err := Start(ctx, Options{
		DataDir:   t.TempDir(),
		NodeName:  "home-nat",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		IsNAT:     true,
		JoinToken: infoA.InviteToken,
	})
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}
	defer appB.Close()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if len(appA.Snapshot().Nodes) >= 2 && len(appB.Snapshot().Nodes) >= 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(appA.Snapshot().Nodes) < 2 {
		t.Fatalf("NAT node did not sync to public node")
	}

	pubPort := freePort(t)
	if _, err := appA.PutConnection(topology.Connection{
		ID:           "conn-nat-relay",
		Name:         "NAT Relay",
		Mode:         topology.ConnectionForward,
		ListenNodeID: infoA.NodeID,
		ListenAddr:   fmt.Sprintf("127.0.0.1:%d", pubPort),
		TargetNodeID: infoB.NodeID,
		TargetAddr:   backendAddr,
		Enabled:      true,
	}); err != nil {
		t.Fatalf("PutConnection: %v", err)
	}

	waitForHTTPBody(t, fmt.Sprintf("http://127.0.0.1:%d/", pubPort), "portrait-e2e-nat-relay-ok", 12*time.Second)
}

func TestRestartWithSameUIPasswordKeepsSessions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()
	opts := Options{
		DataDir:     dir,
		NodeName:    "restart-node",
		UIAddr:      "127.0.0.1:0",
		MeshAddr:    "127.0.0.1:0",
		UIPassword:  "restart-password",
		NetworkName: "Restart Test",
	}

	first, _, err := Start(ctx, opts)
	if err != nil {
		t.Fatalf("Start first: %v", err)
	}
	passwordHash := first.crdt.GetConfig().PasswordHash
	token, err := first.Login("restart-password")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close first: %v", err)
	}
	time.Sleep(300 * time.Millisecond)

	second, _, err := Start(ctx, opts)
	if err != nil {
		t.Fatalf("Start second: %v", err)
	}
	defer second.Close()

	if got := second.crdt.GetConfig().PasswordHash; got != passwordHash {
		t.Fatal("restart with the same password rewrote the password hash")
	}
	if !second.VerifySession(token) {
		t.Fatal("session issued before restart should remain valid")
	}
}

func TestJoinedNodeNeverMintsNetworkPassword(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	founder, infoA, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "founder",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "founder-secret",
	})
	if err != nil {
		t.Fatalf("Start founder: %v", err)
	}
	token := infoA.InviteToken
	if err := founder.Close(); err != nil {
		t.Fatalf("Close founder: %v", err)
	}

	dir := t.TempDir()
	joiner, _, err := Start(ctx, Options{
		DataDir:   dir,
		NodeName:  "joiner",
		UIAddr:    "127.0.0.1:0",
		MeshAddr:  "127.0.0.1:0",
		JoinToken: token,
	})
	if err != nil {
		t.Fatalf("Start joiner: %v", err)
	}
	if err := joiner.Close(); err != nil {
		t.Fatalf("Close joiner: %v", err)
	}

	restarted, info, err := Start(ctx, Options{DataDir: dir, UIAddr: "127.0.0.1:0", MeshAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Restart joiner: %v", err)
	}
	defer restarted.Close()
	if hash := restarted.crdt.GetConfig().PasswordHash; hash != "" || info.InitialPassword != "" {
		t.Fatal("a joined node restarted before config sync must not mint a network password")
	}
}

func TestUpdateListenersPersistsAndCanDisableWebUI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()
	first, _, err := Start(ctx, Options{
		DataDir:    dir,
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	newUI := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	newMesh := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	updated, err := first.UpdateListeners(newUI, newMesh, []string{"203.0.113.10"})
	if err != nil {
		t.Fatalf("UpdateListeners: %v", err)
	}
	if updated.RestartRequired {
		t.Fatal("listener update should apply live")
	}
	if updated.UIActiveAddr != newUI || updated.MeshActiveAddr != newMesh {
		t.Fatalf("active listeners = %q %q, want %q %q", updated.UIActiveAddr, updated.MeshActiveAddr, newUI, newMesh)
	}
	if first.UIListenAddr() != newUI || first.MeshListenAddr() != newMesh {
		t.Fatalf("app listeners = %q %q, want %q %q", first.UIListenAddr(), first.MeshListenAddr(), newUI, newMesh)
	}
	resp, err := http.Get("http://" + newUI + "/api/auth/status")
	if err != nil {
		t.Fatalf("request rebound WebUI: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebound WebUI status = %d", resp.StatusCode)
	}

	local, err := first.store.LoadLocalState()
	if err != nil {
		t.Fatalf("LoadLocalState: %v", err)
	}
	wantAdvertise := fmt.Sprintf("203.0.113.10:%d", AddrPort(newMesh, 0))
	if local.UIAddr != newUI || local.MeshAddr != newMesh {
		t.Fatalf("saved listeners = %q %q, want %q %q", local.UIAddr, local.MeshAddr, newUI, newMesh)
	}
	if len(local.Advertise) != 1 || local.Advertise[0] != wantAdvertise {
		t.Fatalf("saved advertise = %v, want [%s]", local.Advertise, wantAdvertise)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	restarted, info, err := Start(ctx, Options{DataDir: dir, DisableTUN: true})
	if err != nil {
		t.Fatalf("restart with saved listeners: %v", err)
	}
	if info.UIAddr != newUI || info.MeshAddr != newMesh {
		t.Fatalf("restarted listeners = %q %q, want %q %q", info.UIAddr, info.MeshAddr, newUI, newMesh)
	}
	if listeners := restarted.Snapshot().Listeners; listeners == nil || listeners.RestartRequired {
		t.Fatalf("restarted listener settings = %+v", listeners)
	}

	updated, err = restarted.UpdateListeners(UIListenOff, newMesh, nil)
	if err != nil {
		t.Fatalf("disable WebUI: %v", err)
	}
	if updated.RestartRequired || updated.UIAddr != UIListenOff || updated.UIActiveAddr != "" {
		t.Fatalf("disabled WebUI settings = %+v", updated)
	}
	if restarted.UIListenAddr() != "" {
		t.Fatalf("WebUI listener still active at %q", restarted.UIListenAddr())
	}
	if err := restarted.Close(); err != nil {
		t.Fatalf("Close restarted: %v", err)
	}

	headless, info, err := Start(ctx, Options{DataDir: dir, DisableTUN: true})
	if err != nil {
		t.Fatalf("restart with WebUI disabled: %v", err)
	}
	defer headless.Close()
	if info.UIAddr != "" || headless.UIListenAddr() != "" {
		t.Fatalf("WebUI listener still active: info=%q app=%q", info.UIAddr, headless.UIListenAddr())
	}
	listeners := headless.Snapshot().Listeners
	if listeners == nil || listeners.UIAddr != UIListenOff || listeners.UIActiveAddr != "" || listeners.RestartRequired {
		t.Fatalf("headless listener settings = %+v", listeners)
	}
}

func TestUpdateListenersRebindsMeshAndReconnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	first, infoA, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "rebind-a",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		Advertise:  []string{"127.0.0.1"},
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	defer first.Close()

	second, infoB, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "rebind-b",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		Advertise:  []string{"127.0.0.1"},
		JoinToken:  infoA.InviteToken,
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}
	defer second.Close()

	waitPing := func(label string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			pingCtx, pingCancel := context.WithTimeout(ctx, 2*time.Second)
			err := first.PingNode(pingCtx, infoB.NodeID)
			pingCancel()
			if err == nil {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("%s: peer did not become reachable", label)
	}
	waitPing("initial mesh")

	nextMeshPort := freePort(t)
	nextMesh := fmt.Sprintf("127.0.0.1:%d", nextMeshPort)
	nextAdvertise := []string{nextMesh}
	current := second.Snapshot().Listeners
	if current == nil {
		t.Fatal("missing listener settings")
	}
	updated, err := second.UpdateListeners(current.UIAddr, nextMesh, nextAdvertise)
	if err != nil {
		t.Fatalf("live mesh rebind: %v", err)
	}
	if updated.RestartRequired {
		t.Fatalf("mesh rebind should apply live: %+v", updated)
	}
	if updated.MeshAddr != nextMesh || updated.MeshActiveAddr != nextMesh {
		t.Fatalf("mesh listeners = %+v, want %s", updated, nextMesh)
	}
	if second.MeshListenAddr() != nextMesh {
		t.Fatalf("MeshListenAddr = %q, want %q", second.MeshListenAddr(), nextMesh)
	}
	waitPing("rebound mesh")
}

func TestUpdateListenersRebindsWebUIInPlace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	oldUI := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	oldMesh := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	node, _, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		UIAddr:     oldUI,
		MeshAddr:   oldMesh,
		Advertise:  []string{"127.0.0.1"},
		UIPassword: "testpass",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer node.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 5 * time.Second, Jar: jar}
	base := "http://" + oldUI
	resp, raw := apiRequest(t, client, http.MethodPost, base+"/api/auth/login", map[string]string{
		"password": "testpass",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %s", resp.StatusCode, raw)
	}

	nextUI := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	resp, raw = apiRequest(t, client, http.MethodPut, base+"/api/local/listeners", map[string]any{
		"uiAddr":    nextUI,
		"meshAddr":  oldMesh,
		"advertise": []string{"127.0.0.1"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update listeners = %d %s", resp.StatusCode, raw)
	}
	if got := node.UIListenAddr(); got != nextUI {
		t.Fatalf("UIListenAddr = %q, want %q", got, nextUI)
	}

	resp, raw = apiRequest(t, client, http.MethodGet, "http://"+nextUI+"/api/topology", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebound WebUI topology = %d %s", resp.StatusCode, raw)
	}
}

func TestUpdateMeshCIDRAndPing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a, info, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "cidr-node",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "test-password",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer a.Close()

	if err := a.PingNode(ctx, info.NodeID); err != nil {
		t.Fatalf("PingNode self: %v", err)
	}
	updated, err := a.UpdateMeshCIDR("10.99.0.0/16")
	if err != nil {
		t.Fatalf("UpdateMeshCIDR: %v", err)
	}
	if updated != "10.99.0.0/16" {
		t.Fatalf("updated CIDR = %q, want 10.99.0.0/16", updated)
	}
	a.runReconcile()
	node, ok := a.crdt.GetNode(info.NodeID)
	if !ok {
		t.Fatal("local node missing after CIDR update")
	}
	if !strings.HasPrefix(node.MeshIP, "10.99.") {
		t.Fatalf("local node MeshIP = %q, want 10.99.x.x", node.MeshIP)
	}
}

func TestJoinNetworkAtRuntime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	founder, founderInfo, err := Start(ctx, Options{
		DataDir:     t.TempDir(),
		NodeName:    "founder",
		NetworkName: "Target Mesh",
		UIAddr:      "127.0.0.1:0",
		MeshAddr:    "127.0.0.1:0",
		UIPassword:  "test-password",
		DisableTUN:  true,
	})
	if err != nil {
		t.Fatalf("Start founder: %v", err)
	}
	defer founder.Close()

	joiner, joinerInfo, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "joiner",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "test-password",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("Start joiner: %v", err)
	}
	defer joiner.Close()

	// Joining with a full pasted CLI command switches joiner into founder's network.
	pasted := "portrait join " + founderInfo.InviteToken + " --nat"
	already, err := joiner.JoinNetwork(pasted)
	if err != nil {
		t.Fatalf("JoinNetwork: %v", err)
	}
	if already {
		t.Fatal("expected alreadyMember=false when switching to a different network")
	}
	if joiner.SelfID() == joinerInfo.NodeID {
		t.Fatal("switching networks should mint a fresh node identity")
	}

	// Calling JoinNetwork again with the same network reports alreadyMember=true.
	already, err = joiner.JoinNetwork(founderInfo.InviteToken)
	if err != nil {
		t.Fatalf("JoinNetwork repeat: %v", err)
	}
	if !already {
		t.Fatal("expected alreadyMember=true when already in target network")
	}
}
