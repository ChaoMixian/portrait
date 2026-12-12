package desktop

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	desktopAuthPath   = "/_desktop/auth"
	desktopCookieName = "portrait_desktop"
)

// Bridge exposes the owner-only Portrait Unix control socket to the embedded
// desktop webview over a random loopback port protected by a one-time launch
// token and an HttpOnly SameSite=Strict cookie.
type Bridge struct {
	addr           string
	server         *http.Server
	bootstrapToken string
	sessionToken   string
	bootstrapUsed  atomic.Bool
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
		proxy.ServeHTTP(w, r)
	})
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
