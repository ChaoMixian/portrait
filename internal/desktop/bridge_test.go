package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"portrait/internal/app"
)

func TestBridgeAuthAndWebSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir, err := os.MkdirTemp("", "pt-desk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	node, info, err := app.Start(ctx, app.Options{
		DataDir:    dir,
		NodeName:   "desk-node",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "secret-password",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer node.Close()

	bridge, err := NewBridge(app.SocketPath(dir))
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer bridge.Close()

	// Unauthenticated request is rejected.
	resp, err := http.Get(bridge.BaseURL() + "/api/auth/status")
	if err != nil {
		t.Fatalf("unauth GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauth status = %d, want 403", resp.StatusCode)
	}

	// One-time bootstrap URL sets the session cookie and redirects to /.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err = client.Get(bridge.LaunchURL())
	if err != nil {
		t.Fatalf("bootstrap GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("bootstrap response = %d loc=%q, want 302 /", resp.StatusCode, resp.Header.Get("Location"))
	}

	// A second client cannot reuse the one-time bootstrap token.
	resp, err = http.Get(bridge.LaunchURL())
	if err != nil {
		t.Fatalf("replayed bootstrap GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("replayed bootstrap status = %d, want 403", resp.StatusCode)
	}

	// Authenticated client sees authenticated=true from /api/auth/status.
	resp, err = client.Get(bridge.BaseURL() + "/api/auth/status")
	if err != nil {
		t.Fatalf("auth status GET: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth status = %d %s", resp.StatusCode, body)
	}
	var status struct {
		Authenticated bool   `json:"authenticated"`
		NodeID        string `json:"nodeId"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		t.Fatalf("decode auth status: %v", err)
	}
	if !status.Authenticated || status.NodeID != info.NodeID {
		t.Fatalf("auth status = %+v, want authenticated=true nodeId=%s", status, info.NodeID)
	}

	// WebSocket upgrade over the loopback bridge works with the session cookie and matching Origin.
	parsedBase, _ := url.Parse(bridge.BaseURL())
	cookies := jar.Cookies(parsedBase)
	header := http.Header{}
	header.Set("Origin", bridge.BaseURL())
	for _, c := range cookies {
		header.Add("Cookie", c.String())
	}
	wsURL := "ws://" + strings.TrimPrefix(bridge.BaseURL(), "http://") + "/ws/events"
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, wsResp, err := dialer.Dial(wsURL, header)
	if err != nil {
		code := 0
		if wsResp != nil {
			code = wsResp.StatusCode
		}
		t.Fatalf("ws dial failed (status %d): %v", code, err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, msg, err := conn.ReadMessage(); err != nil || !strings.Contains(string(msg), `"snapshot"`) {
		t.Fatalf("ws initial message err=%v body=%q", err, string(msg))
	}

	// Cross-origin WebSocket attempt is rejected even with the cookie.
	badHeader := header.Clone()
	badHeader.Set("Origin", "https://evil.example")
	if badConn, badResp, err := dialer.Dial(wsURL, badHeader); err == nil {
		_ = badConn.Close()
		t.Fatal("cross-origin WebSocket should be rejected")
	} else if badResp != nil && badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin ws status = %d, want 403", badResp.StatusCode)
	}

	// Desktop info & autostart endpoints work through the authenticated bridge.
	autostartOn := false
	uninstalled := false
	bridge.SetHooks(BridgeHooks{
		AutostartStatus: func() (bool, bool, string) {
			return true, autostartOn, "launchagent"
		},
		SetAutostart: func(enabled bool) (bool, string, error) {
			autostartOn = enabled
			return autostartOn, "launchagent", nil
		},
		UninstallTUNHelper: func() error {
			uninstalled = true
			return nil
		},
	})
	resp, err = client.Get(bridge.BaseURL() + "/_desktop/info")
	if err != nil {
		t.Fatalf("desktop info GET: %v", err)
	}
	infoBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(infoBody), `"desktop":true`) {
		t.Fatalf("desktop info = %d %s", resp.StatusCode, infoBody)
	}

	putReq, _ := http.NewRequest(http.MethodPut, bridge.BaseURL()+"/_desktop/autostart", strings.NewReader(`{"enabled":true}`))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Origin", bridge.BaseURL())
	resp, err = client.Do(putReq)
	if err != nil {
		t.Fatalf("desktop autostart PUT: %v", err)
	}
	autoBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !autostartOn || !strings.Contains(string(autoBody), `"autostartEnabled":true`) {
		t.Fatalf("desktop autostart = %d %s (autostartOn=%v)", resp.StatusCode, autoBody, autostartOn)
	}

	uninstReq, _ := http.NewRequest(http.MethodPost, bridge.BaseURL()+"/_desktop/uninstall-tun-helper", strings.NewReader(`{}`))
	uninstReq.Header.Set("Content-Type", "application/json")
	uninstReq.Header.Set("Origin", bridge.BaseURL())
	resp, err = client.Do(uninstReq)
	if err != nil {
		t.Fatalf("desktop uninstall-tun-helper POST: %v", err)
	}
	uninstBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !uninstalled || !strings.Contains(string(uninstBody), `"ok":true`) {
		t.Fatalf("desktop uninstall-tun-helper = %d %s (uninstalled=%v)", resp.StatusCode, uninstBody, uninstalled)
	}

	// Runtime TUN state & toggle through the bridge.
	tunReq, _ := http.NewRequest(http.MethodPut, bridge.BaseURL()+"/api/tun", strings.NewReader(`{"enabled":false}`))
	tunReq.Header.Set("Content-Type", "application/json")
	tunReq.Header.Set("Origin", bridge.BaseURL())
	resp, err = client.Do(tunReq)
	if err != nil {
		t.Fatalf("tun PUT: %v", err)
	}
	tunBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(tunBody), `"enabled":false`) {
		t.Fatalf("tun PUT = %d %s", resp.StatusCode, tunBody)
	}

	_ = filepath.Clean(dir)
}
