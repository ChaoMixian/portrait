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

	"github.com/wailsapp/wails/v3/pkg/application"
	"portrait/internal/tunhelper"
)

const (
	desktopAuthPath            = "/_desktop/auth"
	desktopInfoPath            = "/_desktop/info"
	desktopAutostartPath       = "/_desktop/autostart"
	desktopElevatePath         = "/_desktop/elevate-tun"
	desktopUninstallHelperPath = "/_desktop/uninstall-tun-helper"
	desktopLocalePath          = "/_desktop/locale"
	desktopPrefsPath           = "/_desktop/prefs"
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
	NativeWindows         bool   `json:"nativeWindows"`
	Notch                 bool   `json:"notch"`
	TrayPanel             bool   `json:"trayPanel"`
	QuickShortcut         string `json:"quickShortcut,omitempty"`
}

// BridgeHooks connects bridge control endpoints (such as autostart) to the
// running Wails desktop shell.
type BridgeHooks struct {
	AutostartStatus    func() (supported bool, enabled bool, strategy string)
	SetAutostart       func(enabled bool) (bool, string, error)
	ElevateTUN         func() (relaunched bool, err error)
	UninstallTUNHelper func() error
	SetLocale          func(locale string)
	// Info adds shell capabilities to /_desktop/info.
	Info func(info *DesktopInfo)
	// Prefs and SetPrefs back /_desktop/prefs.
	Prefs    func() Prefs
	SetPrefs func(next Prefs) (Prefs, error)
	// Message receives window messages the bridge does not handle itself.
	Message func(window application.Window, message string)
}

// BridgeOptions configures the loopback bridge. The defaults are the
// production desktop shell: a random loopback port, one bootstrap token, and
// no origins besides the bridge itself.
type BridgeOptions struct {
	// Addr is the loopback listen address. Empty means 127.0.0.1:0.
	Addr string
	// AllowedOrigins are extra browser origins allowed to use the bridge.
	// Development sets the Vite dev server here so its proxy can forward
	// /api, /ws and /_desktop requests.
	AllowedOrigins []string
	// AllowBootstrapReplay lets the launch URL authenticate more than once.
	// Development uses it so "open in browser" can sign in beside the window.
	AllowBootstrapReplay bool
}

// Bridge exposes the owner-only Portrait Unix control socket to the embedded
// desktop webview over a random loopback port protected by a one-time launch
// token and an HttpOnly SameSite=Strict cookie.
type Bridge struct {
	addr                 string
	server               *http.Server
	bootstrapToken       string
	sessionToken         string
	bootstrapUsed        atomic.Bool
	trayToken            string
	trayUsed             atomic.Bool
	allowBootstrapReplay bool
	allowedOrigins       map[string]struct{}
	hooksMu              sync.RWMutex
	hooks                BridgeHooks
	closeOnce            sync.Once
	closeErr             error
}

// NewBridge starts an authenticated loopback HTTP/WebSocket bridge backed by
// the local Portrait control socket at sockPath.
func NewBridge(sockPath string) (*Bridge, error) {
	return NewBridgeWithOptions(sockPath, BridgeOptions{})
}

// NewBridgeWithOptions is NewBridge with development options.
func NewBridgeWithOptions(sockPath string, opts BridgeOptions) (*Bridge, error) {
	if strings.TrimSpace(sockPath) == "" {
		return nil, errors.New("desktop: control socket path is required")
	}
	bootstrapToken, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("desktop: generate bootstrap token: %w", err)
	}
	trayToken, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("desktop: generate tray token: %w", err)
	}
	sessionToken, err := randomHex(32)
	if err != nil {
		return nil, fmt.Errorf("desktop: generate session token: %w", err)
	}

	listenAddr := strings.TrimSpace(opts.Addr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	if !isLoopbackListenAddr(listenAddr) {
		return nil, fmt.Errorf("desktop: bridge address %q is not loopback", listenAddr)
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("desktop: listen loopback bridge: %w", err)
	}

	upstreamURL, _ := url.Parse("http://portrait.local")
	// The upstream is a local Unix socket. Bound the dial and header wait so a
	// stopped node cannot leave the webview's requests hanging.
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sockPath)
		},
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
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
		addr:                 ln.Addr().String(),
		bootstrapToken:       bootstrapToken,
		trayToken:            trayToken,
		sessionToken:         sessionToken,
		allowBootstrapReplay: opts.AllowBootstrapReplay,
		allowedOrigins:       make(map[string]struct{}, len(opts.AllowedOrigins)),
	}
	for _, origin := range opts.AllowedOrigins {
		if normalized := normalizeOrigin(origin); normalized != "" {
			bridge.allowedOrigins[normalized] = struct{}{}
		}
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
	return b.LaunchURLFor("")
}

// LaunchURLFor returns a bootstrap URL that redirects to next after setting
// the desktop session cookie. Development passes the Vite dev server URL.
func (b *Bridge) LaunchURLFor(next string) string {
	return b.launchURL(b.bootstrapToken, next)
}

func (b *Bridge) launchURL(token, next string) string {
	query := url.Values{}
	query.Set("token", token)
	if strings.TrimSpace(next) != "" {
		query.Set("next", next)
	}
	return fmt.Sprintf("http://%s%s?%s", b.addr, desktopAuthPath, query.Encode())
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
		if origin := r.Header.Get("Origin"); origin != "" && origin != expectedOrigin && !b.originAllowed(origin) {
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
		case desktopPrefsPath:
			b.handleDesktopPrefs(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func (b *Bridge) handleDesktopPrefs(w http.ResponseWriter, r *http.Request) {
	hooks := b.getHooks()
	if hooks.Prefs == nil || hooks.SetPrefs == nil {
		writeDesktopError(w, http.StatusNotImplemented, errors.New("preferences unavailable"))
		return
	}
	var prefs Prefs
	switch r.Method {
	case http.MethodGet:
		prefs = hooks.Prefs()
	case http.MethodPut:
		next := hooks.Prefs()
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&next); err != nil {
			writeDesktopError(w, http.StatusBadRequest, errors.New("invalid request"))
			return
		}
		saved, err := hooks.SetPrefs(next)
		if err != nil {
			writeDesktopError(w, http.StatusInternalServerError, err)
			return
		}
		prefs = saved
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(prefs)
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
	hooks := b.getHooks()
	if hooks.AutostartStatus != nil {
		info.AutostartSupported, info.AutostartEnabled, info.AutostartStrategy = hooks.AutostartStatus()
	}
	if hooks.Info != nil {
		hooks.Info(&info)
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
	used := &b.bootstrapUsed
	if constantTimeEqual(token, b.trayToken) {
		used = &b.trayUsed
	} else if !constantTimeEqual(token, b.bootstrapToken) {
		http.Error(w, "invalid desktop token", http.StatusForbidden)
		return
	}
	next := strings.TrimSpace(r.URL.Query().Get("next"))
	if !b.allowNext(next) {
		http.Error(w, "invalid desktop redirect", http.StatusBadRequest)
		return
	}
	if !used.CompareAndSwap(false, true) {
		// Allow a reload if the same webview already holds the session cookie,
		// or any replay in development so the tray can open a second browser.
		if !b.allowBootstrapReplay {
			if cookie, err := r.Cookie(desktopCookieName); err != nil || !constantTimeEqual(cookie.Value, b.sessionToken) {
				http.Error(w, "desktop token already used", http.StatusForbidden)
				return
			}
		}
	}
	if next == "" {
		next = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     desktopCookieName,
		Value:    b.sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, next, http.StatusFound)
}

func normalizeOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (b *Bridge) originAllowed(origin string) bool {
	_, ok := b.allowedOrigins[normalizeOrigin(origin)]
	return ok
}

func (b *Bridge) handleWindowMessage(window application.Window, message, origin string) {
	if normalizeOrigin(origin) != b.BaseURL() && !b.originAllowed(origin) {
		return
	}
	switch message {
	case "portrait:window:minimize":
		window.Minimise()
	case "portrait:window:toggle-maximize":
		window.ToggleMaximise()
	case "portrait:window:close":
		window.Close()
	case "portrait:window:state":
		window.EmitEvent("portrait:window:maximized", window.IsMaximised())
	default:
		if hooks := b.getHooks(); hooks.Message != nil && strings.HasPrefix(message, "portrait:") {
			hooks.Message(window, message)
		}
	}
}

// allowNext prevents the one-time launch URL from becoming an open redirect.
// Relative paths are fine; absolute URLs must match an explicitly allowed
// origin (the Vite dev server, in development).
func (b *Bridge) allowNext(next string) bool {
	if next == "" {
		return true
	}
	u, err := url.Parse(next)
	if err != nil {
		return false
	}
	if !u.IsAbs() {
		return u.Host == "" && strings.HasPrefix(u.Path, "/")
	}
	_, ok := b.allowedOrigins[normalizeOrigin(u.Scheme+"://"+u.Host)]
	return ok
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
