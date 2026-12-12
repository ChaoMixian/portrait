package desktop

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/tunhelper"
)

const (
	desktopAuthPath            = "/_desktop/auth"
	desktopInfoPath            = "/_desktop/info"
	desktopAutostartPath       = "/_desktop/autostart"
	desktopElevatePath         = "/_desktop/elevate-tun"
	desktopUninstallHelperPath = "/_desktop/uninstall-tun-helper"
	desktopLocalePath          = "/_desktop/locale"
	desktopCookieName          = "portrait_desktop"
)

// DesktopInfo describes the desktop shell environment for the embedded WebUI.
type DesktopInfo struct {
	Desktop               bool   `json:"desktop"`
	Platform              string `json:"platform"`
	TitlebarInset         bool   `json:"titlebarInset"`
	CanElevateTUN         bool   `json:"canElevateTun"`
	CanUninstallTUNHelper bool   `json:"canUninstallTunHelper"`
	AutostartSupported    bool   `json:"autostartSupported"`
	AutostartEnabled      bool   `json:"autostartEnabled"`
	AutostartStrategy     string `json:"autostartStrategy,omitempty"`
}

// BridgeHooks connects bridge control endpoints (such as autostart) to the
// running Wails desktop shell.
type BridgeHooks struct {
	AutostartStatus    func() (supported bool, enabled bool, strategy string)
	SetAutostart       func(enabled bool) (bool, string, error)
	ElevateTUN         func() (relaunched bool, err error)
	UninstallTUNHelper func() error
	SetLocale          func(locale string)
}

// Bridge exposes the owner-only Portrait Unix control socket to the embedded
// desktop webview over a random loopback port protected by a one-time launch
// token and an HttpOnly SameSite=Strict cookie.
type Bridge struct {
	addr           string
	server         *http.Server
	bootstrapToken string
	sessionToken   string
	bootstrapUsed  atomic.Bool
	hooksMu        sync.RWMutex
	hooks          BridgeHooks
	closeOnce      sync.Once
	closeErr       error
}

// NewBridge starts an authenticated loopback HTTP/WebSocket bridge backed by
// the local Portrait control socket at sockPath.
func NewBridge(sockPath string) (*Bridge, error) {
	if strings.TrimSpace(sockPath) == "" {
		return nil, errors.New("desktop: control socket path is required")
	}
	bootstrapToken, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("desktop: generate bootstrap token: %w", err)
	}
	sessionToken, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("desktop: generate session token: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("desktop: listen loopback bridge: %w", err)
	}

	upstreamURL, _ := url.Parse("http://portrait.local")
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", sockPath)
		},
		DisableCompression: true,
	}
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)
	proxy.Transport = transport
	proxy.FlushInterval = -1
	baseDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		baseDirector(req)
		// The local Unix socket rejects requests carrying an Origin header.
		req.Header.Del("Origin")
		stripDesktopCookie(req)
	}

	bridge := &Bridge{
		addr:           ln.Addr().String(),
		bootstrapToken: bootstrapToken,
		sessionToken:   sessionToken,
	}
	bridge.server = &http.Server{
		Handler:           bridge.handler(proxy),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = bridge.server.Serve(ln)
	}()
	return bridge, nil
}

// LaunchURL returns the one-time bootstrap URL that authenticates the embedded
// webview and redirects to the Portrait UI root.
func (b *Bridge) LaunchURL() string {
	return fmt.Sprintf("http://%s%s?token=%s", b.addr, desktopAuthPath, url.QueryEscape(b.bootstrapToken))
}

// BaseURL returns the loopback origin of the bridge.
func (b *Bridge) BaseURL() string {
	return "http://" + b.addr
}

// SetHooks attaches runtime desktop shell callbacks to the bridge.
func (b *Bridge) SetHooks(hooks BridgeHooks) {
	b.hooksMu.Lock()
	b.hooks = hooks
	b.hooksMu.Unlock()
}

func (b *Bridge) getHooks() BridgeHooks {
	b.hooksMu.RLock()
	h := b.hooks
	b.hooksMu.RUnlock()
	return h
}

// Close shuts down the loopback bridge server.
func (b *Bridge) Close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.closeErr = b.server.Shutdown(ctx)
	})
	return b.closeErr
}

func (b *Bridge) handler(proxy http.Handler) http.Handler {
	expectedOrigin := b.BaseURL()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == desktopAuthPath {
			b.handleAuth(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != expectedOrigin {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		cookie, err := r.Cookie(desktopCookieName)
		if err != nil || !constantTimeEqual(cookie.Value, b.sessionToken) {
			http.Error(w, "desktop session required", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case desktopInfoPath:
			b.handleDesktopInfo(w, r)
			return
		case desktopAutostartPath:
			b.handleDesktopAutostart(w, r)
			return
		case desktopElevatePath:
			b.handleDesktopElevate(w, r)
			return
		case desktopUninstallHelperPath:
			b.handleDesktopUninstallHelper(w, r)
			return
		case desktopLocalePath:
			b.handleDesktopLocale(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func (b *Bridge) handleDesktopLocale(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Locale string `json:"locale"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		writeDesktopError(w, http.StatusBadRequest, errors.New("invalid request"))
		return
	}
	if hooks := b.getHooks(); hooks.SetLocale != nil {
		hooks.SetLocale(req.Locale)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// writeDesktopError writes a JSON error with a stable code the WebUI localizes.
func writeDesktopError(w http.ResponseWriter, status int, err error) {
	body := map[string]string{"error": err.Error()}
	if code := tunhelper.ErrorCode(err); code != "" {
		body["code"] = code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (b *Bridge) handleDesktopInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	info := DesktopInfo{
		Desktop:               true,
		Platform:              runtime.GOOS,
		TitlebarInset:         runtime.GOOS == "darwin",
		CanElevateTUN:         canElevateTUN(),
		CanUninstallTUNHelper: canUninstallTUNHelper(),
	}
	if hooks := b.getHooks(); hooks.AutostartStatus != nil {
		info.AutostartSupported, info.AutostartEnabled, info.AutostartStrategy = hooks.AutostartStatus()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

func (b *Bridge) handleDesktopAutostart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hooks := b.getHooks()
	if hooks.SetAutostart == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "autostart unavailable"})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid request"})
		return
	}
	enabled, strategy, err := hooks.SetAutostart(req.Enabled)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"autostartEnabled":  enabled,
		"autostartStrategy": strategy,
	})
}

func (b *Bridge) handleDesktopElevate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hooks := b.getHooks()
	if hooks.ElevateTUN == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "elevation unavailable"})
		return
	}
	relaunched, err := hooks.ElevateTUN()
	if err != nil {
		writeDesktopError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":         true,
		"relaunched": relaunched,
	})
}

func (b *Bridge) handleDesktopUninstallHelper(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hooks := b.getHooks()
	if hooks.UninstallTUNHelper == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "helper uninstall unavailable"})
		return
	}
	if err := hooks.UninstallTUNHelper(); err != nil {
		writeDesktopError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (b *Bridge) handleAuth(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if !constantTimeEqual(token, b.bootstrapToken) {
		http.Error(w, "invalid desktop token", http.StatusForbidden)
		return
	}
	if !b.bootstrapUsed.CompareAndSwap(false, true) {
		// Allow a reload if the same webview already holds the session cookie.
		if cookie, err := r.Cookie(desktopCookieName); err != nil || !constantTimeEqual(cookie.Value, b.sessionToken) {
			http.Error(w, "desktop token already used", http.StatusForbidden)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     desktopCookieName,
		Value:    b.sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusFound)
}

func stripDesktopCookie(req *http.Request) {
	cookies := req.Cookies()
	if len(cookies) == 0 {
		return
	}
	req.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name == desktopCookieName {
			continue
		}
		req.AddCookie(c)
	}
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
