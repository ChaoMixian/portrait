package webui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"portrait/internal/plugin"
	"portrait/internal/topology"
)

type pluginMock struct {
	*mockController
	manager *plugin.Manager
}

func (c *pluginMock) Plugins() *plugin.Manager { return c.manager }
func (c *pluginMock) PutPluginDeployment(d topology.PluginDeployment) error {
	_, err := c.crdt.PutPluginDeployment(d)
	return err
}
func TestPluginAPIAuthAndPagePermissions(t *testing.T) {
	base := newMockController(t)
	m, err := plugin.New(plugin.Options{DataDir: t.TempDir(), Self: base.SelfID, Snapshot: base.Snapshot, Deployments: base.crdt.PluginDeployments})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := plugin.Archive(map[string][]byte{"portrait.plugin.json": []byte("{\"id\":\"page\",\"name\":\"Page\",\"version\":\"1.0.0\",\"build\":1,\"api\":1,\"page\":\"web/index.html\"}"), "web/index.html": []byte("<!doctype html><html><head></head><body>Hello</body></html>")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Packages.Install(raw)
	if err != nil {
		t.Fatal(err)
	}
	d := topology.PluginDeployment{ID: "page", Digest: p.Digest, Enabled: true}
	if _, err = base.crdt.PutPluginDeployment(d); err != nil {
		t.Fatal(err)
	}
	server, err := New(&pluginMock{base, m})
	if err != nil {
		t.Fatal(err)
	}
	token, err := base.Login("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, auth bool, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		server.Handler().ServeHTTP(rr, req)
		return rr
	}
	if rr := request("GET", "/api/plugins", false, nil); rr.Code != 401 {
		t.Fatal("plugin catalog bypasses auth", rr.Code)
	}
	if rr := request("GET", "/ws/plugins/stream?resource=page/node/key&channel=echo", false, nil); rr.Code != 401 {
		t.Fatal("stream bypasses auth", rr.Code)
	}
	if rr := request("GET", "/api/plugins/page?digest="+p.Digest, true, nil); rr.Code != 200 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	if rr := request("GET", "/api/plugins/page/resources?digest="+p.Digest, true, nil); rr.Code != 403 {
		t.Fatal("undeclared read accepted", rr.Code)
	}
	if rr := request("POST", "/api/plugins/page/invoke?digest="+p.Digest, true, []byte("{}")); rr.Code != 403 {
		t.Fatal("undeclared invocation accepted", rr.Code)
	}
	if rr := request(http.MethodPost, "/api/plugins/install", true, []byte("{\"digest\":\""+p.Digest+"\"}")); rr.Code != 201 {
		t.Fatal("known package network install failed", rr.Code, rr.Body.String())
	}
	deployments := base.crdt.PluginDeployments()
	if len(deployments) != 1 || !deployments[0].Enabled {
		t.Fatalf("network install deployment = %+v", deployments)
	}
	d.Enabled = false
	_, _ = base.crdt.PutPluginDeployment(d)
	if rr := request(http.MethodGet, "/api/plugins/page?digest="+p.Digest, true, nil); rr.Code == 200 {
		t.Fatal("disabled page still loadable")
	}
	if rr := request(http.MethodPost, "/api/plugins/packages", true, []byte("invalid archive")); rr.Code != 400 {
		t.Fatal("bad archive accepted", rr.Code)
	}
}
