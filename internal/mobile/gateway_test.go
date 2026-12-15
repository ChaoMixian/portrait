package mobile

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestGatewayAuthentication(t *testing.T) {
	g, err := NewGateway(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "" || r.URL.Query().Has("mobile_token") {
			t.Error("credentials or origin reached owner handler")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, test := range []struct {
		name, origin, token, path, method string
		status                            int
	}{
		{"no token", "null", "", "/api/topology", "GET", 401},
		{"wrong token", "null", "wrong", "/api/topology", "GET", 401},
		{"web origin", "https://example.com", g.Token, "/api/topology", "GET", 403},
		{"android", "https://wails.localhost", g.Token, "/api/topology", "GET", 204},
		{"ios", "null", g.Token, "/api/topology", "GET", 204},
		{"preflight", "https://wails.localhost", "", "/api/topology", "OPTIONS", 204},
		{"private path", "null", g.Token, "/private", "GET", 404},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, _ := http.NewRequest(test.method, g.URL+test.path, nil)
			req.Header.Set("Origin", test.origin)
			if test.token != "" {
				req.Header.Set("Authorization", "Bearer "+test.token)
			}
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != test.status {
				t.Fatalf("status %d, want %d", response.StatusCode, test.status)
			}
		})
	}
	dir := t.TempDir()
	if err = g.Publish(dir); err != nil {
		t.Fatal(err)
	}
	mode, err := os.Stat(filepath.Join(dir, ConnectionFile))
	if err != nil {
		t.Fatal(err)
	}
	if mode.Mode().Perm() != 0600 {
		t.Fatalf("descriptor mode %o", mode.Mode().Perm())
	}
	connection, err := ReadConnection(dir)
	if err != nil || connection != g.Connection {
		t.Fatalf("descriptor mismatch: %v", err)
	}
}

func TestGatewayClosesWebSockets(t *testing.T) {
	upgrade := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	g, err := NewGateway(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer socket.Close()
		for {
			if _, _, err = socket.ReadMessage(); err != nil {
				return
			}
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	socket, _, err := websocket.DefaultDialer.Dial(strings.Replace(g.URL, "http:", "ws:", 1)+"/ws/events?mobile_token="+g.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	_ = g.Close()
	_ = socket.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = socket.ReadMessage(); err == nil {
		t.Fatal("WebSocket survived service shutdown")
	}
	if netError, ok := err.(interface{ Timeout() bool }); ok && netError.Timeout() {
		t.Fatal("WebSocket timed out instead of closing")
	}
}

func TestGatewayRejectsDescriptorWithRemoteHost(t *testing.T) {
	dir := t.TempDir()
	payload, _ := json.Marshal(Connection{URL: "http://example.com:80", Token: strings.Repeat("a", 64)})
	if err := os.WriteFile(filepath.Join(dir, ConnectionFile), payload, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadConnection(dir); err == nil {
		t.Fatal("remote endpoint accepted")
	}
}
