package webui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"portrait/internal/plugin"
	"portrait/internal/topology"
	sdkassets "portrait/packages"
)

type pluginController interface {
	Plugins() *plugin.Manager
	PutPluginDeployment(topology.PluginDeployment) error
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := s.ctrl.(pluginController)
	if !ok || ctrl.Plugins() == nil {
		writeJSON(w, 503, map[string]string{"error": "plugins unavailable"})
		return
	}
	m := ctrl.Plugins()
	fail := func(status int, err error) { writeJSON(w, status, map[string]string{"error": err.Error()}) }
	path := strings.TrimPrefix(r.URL.Path, "/api/plugins")
	switch {
	case r.Method == "GET" && path == "":
		writeJSON(w, 200, map[string]any{"packages": m.Packages.List(), "deployments": m.Deployments(), "protocol": plugin.Protocol, "builtins": m.BuiltinPackages()})
	case r.Method == "POST" && (path == "/packages" || path == "/install"):
		var p plugin.Package
		var err error
		if path == "/install" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var request struct {
				Digest string `json:"digest"`
			}
			if err = decodeJSON(w, r, &request); err == nil {
				p, err = m.Ensure(r.Context(), request.Digest)
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, plugin.MaxPackage)
			var body []byte
			body, err = io.ReadAll(r.Body)
			if err == nil {
				p, err = m.Packages.Install(body)
			}
		}
		if err != nil {
			fail(400, err)
			return
		}
		if path == "/install" {
			d := topology.PluginDeployment{ID: p.Manifest.ID, Digest: p.Digest, Enabled: true}
			for _, existing := range m.Deployments() {
				if existing.ID == d.ID && !existing.Removed {
					d.Config = existing.Config
					d.Enabled = existing.Enabled
				}
			}
			if err = ctrl.PutPluginDeployment(d); err != nil {
				fail(400, err)
				return
			}
		}
		writeJSON(w, 201, p)
	case r.Method == "PUT" && path == "/deployments":
		var d topology.PluginDeployment
		if err := decodeJSON(w, r, &d); err != nil {
			fail(400, err)
			return
		}
		if err := ctrl.PutPluginDeployment(d); err != nil {
			fail(400, err)
			return
		}
		writeJSON(w, 200, d)
	case r.Method == "GET" && path == "/task":
		task, err := m.Task(r.Context(), r.URL.Query().Get("node"), r.URL.Query().Get("id"))
		if err != nil {
			fail(404, err)
			return
		}
		writeJSON(w, 200, task)
	case r.Method == "GET" && path == "/resources":
		writeJSON(w, 200, m.Query(r.Context()))
	case r.Method == "POST" && (path == "/invoke" || path == "/page/invoke"):
		if path == "/page/invoke" {
			p, err := m.PagePackage(r.URL.Query().Get("digest"), "")
			if err != nil {
				fail(404, err)
				return
			}
			if !slices.Contains(p.Manifest.Permissions, "resources:invoke") {
				http.Error(w, "permission denied", 403)
				return
			}
		}
		var req plugin.Invoke
		if err := decodeJSON(w, r, &req); err != nil {
			fail(400, err)
			return
		}
		task, err := m.Invoke(r.Context(), req)
		if err != nil {
			fail(502, err)
			return
		}
		writeJSON(w, 200, task)
	case r.Method == "GET" && path == "/events":
		f, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			view := m.Query(r.Context())
			b, _ := json.Marshal(view)
			http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			f.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
			}
		}
	case r.Method == "GET" && path == "/page":
		digest := r.URL.Query().Get("digest")
		p, err := m.Ensure(r.Context(), digest)
		if err != nil {
			fail(404, err)
			return
		}
		active := false
		for _, d := range m.Deployments() {
			if d.Digest == digest && d.Enabled {
				active = true
			}
		}
		if !active {
			http.Error(w, "plugin is not enabled", 409)
			return
		}
		b, err := m.Packages.Asset(digest, p.Manifest.Page)
		if err != nil {
			fail(404, err)
			return
		}
		sdk, err := sdkassets.Files.ReadFile("plugin-ui/bridge.js")
		if err != nil {
			fail(500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"html": string(b), "bridge": string(sdk), "manifest": p.Manifest})
	case r.Method == "GET" && path == "/page/resources":
		p, err := m.PagePackage(r.URL.Query().Get("digest"), "")
		if err != nil {
			fail(404, err)
			return
		}
		if !slices.Contains(p.Manifest.Permissions, "resources:read") {
			http.Error(w, "permission denied", 403)
			return
		}
		writeJSON(w, 200, plugin.ResourceView(m.Query(r.Context())))
	default:
		http.NotFound(w, r)
	}
}
