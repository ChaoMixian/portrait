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

	// The hidden tray may start first, with a separate cookie jar.
	shell := &shell{opts: Options{Bridge: bridge}, pageBase: bridge.BaseURL()}
	trayURL := shell.trayLaunchURL()
	for _, want := range []int{http.StatusFound, http.StatusForbidden} {
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		resp, err := client.Get(trayURL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("tray status = %d, want %d", resp.StatusCode, want)
		}
		if want == http.StatusFound && (resp.Header.Get("Location") != "/tray" || len(resp.Cookies()) == 0) {
			t.Fatal("expected authenticated tray redirect")
		}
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

func TestBridgeDevOriginAndBootstrapReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Keep the Unix socket path short: macOS caps sockaddr_un at 104 bytes.
	dir, err := os.MkdirTemp("", "pt-dev-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	node, _, err := app.Start(ctx, app.Options{
		DataDir:    dir,
		NodeName:   "desk-dev-node",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "secret-password",
		DisableTUN: true,
	})
	if err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer node.Close()

	bridge, err := NewBridgeWithOptions(app.SocketPath(dir), BridgeOptions{
		AllowedOrigins:       []string{"http://127.0.0.1:5173"},
		AllowBootstrapReplay: true,
	})
	if err != nil {
		t.Fatalf("NewBridgeWithOptions: %v", err)
	}
	defer bridge.Close()

	noRedirect := &http.Client{
		Jar: mustCookieJar(t),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// A foreign next is rejected before the one-time token is consumed.
	resp, err := noRedirect.Get(bridge.LaunchURLFor("https://evil.example/"))
	if err != nil {
		t.Fatalf("foreign next GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("foreign next status = %d, want 400", resp.StatusCode)
	}

	// The same token still authenticates and redirects to the dev origin.
	resp, err = noRedirect.Get(bridge.LaunchURLFor("http://127.0.0.1:5173/"))
	if err != nil {
		t.Fatalf("dev bootstrap GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "http://127.0.0.1:5173/" {
		t.Fatalf("dev bootstrap = %d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Requests carrying the Vite origin work; other origins still do not.
	req, _ := http.NewRequest(http.MethodGet, bridge.BaseURL()+"/api/auth/status", nil)
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("dev origin GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dev origin status = %d, want 200", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, bridge.BaseURL()+"/api/auth/status", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatalf("foreign origin GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin status = %d, want 403", resp.StatusCode)
	}

	// Development replay lets the tray open a second, cookie-less browser.
	fresh := &http.Client{
		Jar: mustCookieJar(t),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err = fresh.Get(bridge.LaunchURLFor("http://127.0.0.1:5173/"))
	if err != nil {
		t.Fatalf("replay GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("replay status = %d, want 302", resp.StatusCode)
	}
}

func mustCookieJar(t *testing.T) http.CookieJar {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return jar
}

func TestBridgeRejectsNonLoopbackListenAddr(t *testing.T) {
	if _, err := NewBridgeWithOptions("unused.sock", BridgeOptions{Addr: "0.0.0.0:0"}); err == nil {
		t.Fatal("NewBridgeWithOptions accepted a non-loopback address")
	}
}
