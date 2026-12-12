//go:build !windows

package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"portrait/internal/cli"
)

func TestLocalSocketSkipsAuthButRejectsBrowsers(t *testing.T) {
	srv, ctrl, _ := newTestServer(t)
	dir, err := os.MkdirTemp("", "pt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "p.sock")
	ctx, cancel := context.WithCancel(context.Background())
	if err := srv.ServeLocal(ctx, sock); err != nil {
		t.Fatalf("ServeLocal: %v", err)
	}
	if info, err := os.Stat(sock); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, %v", info, err)
	}
	snap, err := cli.New(sock).Snapshot(ctx)
	if err != nil || snap.SelfID != ctrl.id.NodeID {
		t.Fatalf("local snapshot without auth: %v %q", err, snap.SelfID)
	}
	if snap.Config.PasswordHash != "" {
		t.Fatal("local API must not leak the password hash")
	}
	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("socket file should be removed on shutdown")
}

func TestLocalSocketRejectsOrigin(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec := httptestRecorder()
	req := httptestRequest("GET", "/api/topology")
	req.Header.Set("Origin", "https://evil.example")
	srv.localHandler().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("browser request on local socket = %d", rec.Code)
	}
}

func httptestRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }
func httptestRequest(method, path string) *http.Request {
	return httptest.NewRequest(method, path, nil)
}
