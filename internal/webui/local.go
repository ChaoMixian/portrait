package webui

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"runtime"
	"time"
)

type localRequestKey struct{}

func isLocalRequest(r *http.Request) bool {
	ok, _ := r.Context().Value(localRequestKey{}).(bool)
	return ok
}

// ServeLocal exposes the API on a Unix socket for the local CLI. Requests on
// it skip session auth: access is granted by the socket's file permissions
// (0600, owner only), the same trust model as tailscaled's LocalAPI.
func (s *Server) ServeLocal(ctx context.Context, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = ln.Close()
			return err
		}
		matchSocketOwner(path)
	}
	s.local = &http.Server{Handler: s.localHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.local.Shutdown(shutdownCtx)
		_ = os.Remove(path)
	}()
	go func() { _ = s.local.Serve(ln) }()
	return nil
}

func (s *Server) localHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Browsers cannot reach a Unix socket, but refuse anything that
		// claims to come from a web page all the same.
		if r.Header.Get("Origin") != "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "browser requests are not accepted on the local socket"})
			return
		}
		s.mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localRequestKey{}, true)))
	})
}

// OwnerHandler exposes the owner API to an authenticated in-process host.
// It must never be mounted on an unauthenticated network listener.
func (s *Server) OwnerHandler() http.Handler { return s.localHandler() }
