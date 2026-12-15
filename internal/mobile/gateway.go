package mobile

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ConnectionFile = "mobile-connection.json"

// Connection is shared only through the app-private container and Wails RPC.
type Connection struct {
	URL   string
	Token string
}

type Gateway struct {
	Connection
	server      *http.Server
	mu          sync.Mutex
	connections map[net.Conn]struct{}
}

// NewGateway protects an in-process owner API with a per-service secret.
func NewGateway(owner http.Handler) (*Gateway, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &Gateway{Connection: Connection{URL: "http://" + listener.Addr().String(), Token: hex.EncodeToString(secret)}, connections: make(map[net.Conn]struct{})}
	trusted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.Clone(r.Context())
		request.Header.Del("Origin")
		request.Header.Del("Authorization")
		request.Header.Del("Cookie")
		query := request.URL.Query()
		query.Del("mobile_token")
		request.URL.RawQuery = query.Encode()
		owner.ServeHTTP(w, request)
	})
	g.server = &http.Server{Handler: g.handler(trusted), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
		ConnState: func(conn net.Conn, state http.ConnState) {
			g.mu.Lock()
			defer g.mu.Unlock()
			switch state {
			case http.StateNew:
				g.connections[conn] = struct{}{}
			case http.StateClosed:
				delete(g.connections, conn)
			}
		},
	}
	go func() { _ = g.server.Serve(listener) }()
	return g, nil
}

func mobileOrigin(origin string) bool {
	// WKWebView serializes custom-scheme origins as null on some iOS releases.
	return origin == "" || origin == "null" || origin == "wails://localhost" || origin == "https://wails.localhost"
}
func (g *Gateway) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if !mobileOrigin(origin) {
			http.Error(w, "origin denied", http.StatusForbidden)
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			token = r.URL.Query().Get("mobile_token")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(g.Token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/ws/") {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (g *Gateway) Publish(dir string) error {
	data, err := json.Marshal(g.Connection)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".mobile-connection-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, ConnectionFile))
}
func ReadConnection(dir string) (Connection, error) {
	var result Connection
	data, err := os.ReadFile(filepath.Join(dir, ConnectionFile))
	if err != nil {
		return result, err
	}
	if err = json.Unmarshal(data, &result); err != nil {
		return result, err
	}
	u, err := url.Parse(result.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || len(result.Token) != 64 {
		return Connection{}, errors.New("mobile: invalid connection descriptor")
	}
	return result, nil
}
func (g *Gateway) Close() error {
	err := g.server.Close()
	g.mu.Lock()
	connections := make([]net.Conn, 0, len(g.connections))
	for conn := range g.connections {
		connections = append(connections, conn)
	}
	g.connections = make(map[net.Conn]struct{})
	g.mu.Unlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
	return err
}
