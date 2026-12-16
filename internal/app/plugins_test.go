package app

import (
	"context"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"portrait/internal/topology"
)

func TestNetworkPluginDeploymentsAndMonitor(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun required")
	}
	t.Setenv("PORTRAIT_BUN", bun)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, info, err := Start(ctx, Options{DataDir: t.TempDir(), NodeName: "plugin-a", UIAddr: "127.0.0.1:0", MeshAddr: "127.0.0.1:0", DisableTUN: true, Advertise: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, _, err := Start(ctx, Options{DataDir: t.TempDir(), NodeName: "plugin-b", UIAddr: "127.0.0.1:0", MeshAddr: "127.0.0.1:0", DisableTUN: true, Advertise: []string{"127.0.0.1"}, JoinToken: info.InviteToken})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	waitPlugin := func(fn func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if fn() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("plugin state did not converge")
	}
	waitPlugin(func() bool {
		return len(a.Snapshot().Nodes) == 2 && len(b.Snapshot().Nodes) == 2
	})
	if got := len(a.crdt.PluginDeployments()); got != 0 {
		t.Fatalf("fresh network installed %d builtins by default", got)
	}
	builtins := a.Plugins().BuiltinPackages()
	if len(builtins) != 1 || builtins[0].Manifest.ID != "monitor" || builtins[0].Manifest.Build <= 0 {
		t.Fatalf("bundled builtins = %+v", builtins)
	}
	d := topology.PluginDeployment{ID: builtins[0].Manifest.ID, Digest: builtins[0].Digest, Enabled: true}
	if err = a.PutPluginDeployment(d); err != nil {
		t.Fatal(err)
	}
	waitPlugin(func() bool {
		return len(a.crdt.PluginDeployments()) == 1 && len(b.crdt.PluginDeployments()) == 1
	})
	waitPlugin(func() bool {
		return len(a.Plugins().Local(ctx).Resources) == 1 && len(b.Plugins().Local(ctx).Resources) == 1
	})
	for _, node := range []*App{a, b} {
		view := node.Plugins().Query(ctx)
		if len(view.Nodes) != 2 {
			t.Fatalf("missing peers: %+v", view)
		}
		for _, peer := range view.Nodes {
			if len(peer.Resources) != 1 {
				t.Fatalf("missing monitor from entry %s: %+v", node.SelfID(), peer)
			}
		}
	}
	res, err := http.Get("http://" + a.UIListenAddr() + "/api/plugins/resources")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatal("plugin resource API bypasses authentication")
	}
	d = a.crdt.PluginDeployments()[0]
	d.Enabled = false
	if err = b.PutPluginDeployment(d); err != nil {
		t.Fatal(err)
	}
	waitPlugin(func() bool {
		return !a.crdt.PluginDeployments()[0].Enabled &&
			len(a.Plugins().Local(ctx).Resources) == 0 &&
			len(b.Plugins().Local(ctx).Resources) == 0
	})
	removed := topology.PluginDeployment{ID: "monitor", Digest: strings.Repeat("f", 64), Removed: true}
	if err = b.PutPluginDeployment(removed); err != nil {
		t.Fatalf("remove intent requires a local package: %v", err)
	}
	waitPlugin(func() bool {
		ds := a.crdt.PluginDeployments()
		return len(ds) == 1 && ds[0].Removed && !ds[0].Enabled &&
			len(a.Plugins().Local(ctx).Resources) == 0 &&
			len(b.Plugins().Local(ctx).Resources) == 0
	})
	other, _, err := Start(ctx, Options{DataDir: t.TempDir(), UIAddr: "127.0.0.1:0", MeshAddr: "127.0.0.1:0", DisableTUN: true, Advertise: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	token, _, err := other.InviteToken("")
	if err != nil {
		t.Fatal(err)
	}
	oldID := b.SelfID()
	if _, err = b.JoinNetwork(token); err != nil {
		t.Fatal(err)
	}
	for _, r := range b.Plugins().Local(ctx).Resources {
		if r.Node == oldID {
			t.Fatal("old network resource leaked")
		}
	}
}
