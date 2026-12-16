package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"portrait/internal/topology"
)

func packageBytes(t *testing.T, entry string) []byte {
	t.Helper()
	return packageBytesWithManifest(t, Manifest{ID: "test", Name: "Test", Version: "1.0.0", Build: 1, API: 1, Entry: "main.ts", ResourceTypes: []string{"counter"}}, entry)
}
func packageBytesWithManifest(t *testing.T, manifest Manifest, entry string) []byte {
	t.Helper()
	b, _ := json.Marshal(manifest)
	raw, err := Archive(map[string][]byte{"portrait.plugin.json": b, "main.ts": []byte(entry)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestPackageValidation(t *testing.T) {
	p, err := OpenPackages(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw := packageBytes(t, "export {};")
	pkg, err := p.Install(raw)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Digest != Sum(raw) {
		t.Fatal("wrong digest")
	}
	again, err := p.Install(raw)
	if err != nil || again.Digest != pkg.Digest {
		t.Fatal("not idempotent", err)
	}
	for _, name := range []string{"../escape", "/tmp/escape", "C:/escape", "a\\escape", "AUX.txt", "trailing./file"} {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			w, _ := z.Create(name)
			w.Write([]byte("bad"))
			z.Close()
			if _, err := p.Install(b.Bytes()); err == nil {
				t.Fatal("accepted unsafe path")
			}
		})
	}
	if _, err := p.Asset(pkg.Digest, "main.ts"); err == nil {
		t.Fatal("backend source exposed")
	}
	if _, err := p.Get("../../"); err == nil {
		t.Fatal("invalid digest accepted")
	}
}
func TestBuiltinPackageIsAvailableWithoutDeployment(t *testing.T) {
	raw := packageBytesWithManifest(t, Manifest{
		ID: "builtin", Name: "Builtin", Version: "1.0.0", Build: 1, API: Protocol, Entry: "main.ts",
	}, "export {};")
	m, err := New(Options{
		DataDir:     t.TempDir(),
		Self:        func() string { return "node-a" },
		Snapshot:    func() topology.Snapshot { return topology.Snapshot{} },
		Deployments: func() []topology.PluginDeployment { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.AddBuiltin(raw); err != nil {
		t.Fatal(err)
	}
	builtins := m.BuiltinPackages()
	if len(builtins) != 1 || builtins[0].Manifest.ID != "builtin" || builtins[0].Manifest.Build != 1 {
		t.Fatalf("builtin catalog = %+v", builtins)
	}
	if deployments := m.Deployments(); len(deployments) != 0 {
		t.Fatalf("bundling created deployment intent: %+v", deployments)
	}
	if err = m.AddBuiltin(raw); err == nil {
		t.Fatal("duplicate builtin plugin ID was accepted")
	}
	missingBuild := packageBytesWithManifest(t, Manifest{
		ID: "missing-build", Name: "Missing build", Version: "1.0.0", API: Protocol, Entry: "main.ts",
	}, "export {};")
	if err = m.AddBuiltin(missingBuild); err == nil {
		t.Fatal("package without a positive build was accepted")
	}
}
func builtinMonitor(t *testing.T) []byte {
	t.Helper()
	files := map[string][]byte{}
	root := "../../plugins/monitor"
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		b, e := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = b
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := os.ReadFile("../../packages/plugin-sdk/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	files["sdk/index.ts"] = sdk
	raw, err := Archive(files)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func requireBun(t *testing.T) string {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun 1.4.5 not installed")
	}
	b, err := exec.Command(bun, "--version").Output()
	if err != nil || string(bytes.TrimSpace(b)) != "1.4.5" {
		t.Skip("Bun 1.4.5 required")
	}
	return bun
}
func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition did not converge")
}
func TestNetworkMonitorLifecycle(t *testing.T) {
	bun := requireBun(t)
	raw := builtinMonitor(t)
	var mu sync.RWMutex
	peers := map[string]*Manager{}
	online := map[string]bool{"a": true, "b": true}
	deployments := []topology.PluginDeployment{}
	nodes := []topology.Node{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}}
	for _, id := range []string{"a", "b"} {
		m, err := New(Options{DataDir: t.TempDir(), Bun: bun, Self: func() string { return id }, Snapshot: func() topology.Snapshot { return topology.Snapshot{Nodes: nodes} }, Deployments: func() []topology.PluginDeployment {
			mu.RLock()
			defer mu.RUnlock()
			return append([]topology.PluginDeployment(nil), deployments...)
		}, Dial: func(ctx context.Context, target string, args any) (net.Conn, error) {
			mu.RLock()
			peer, up := peers[target], online[target]
			mu.RUnlock()
			if !up || peer == nil {
				return nil, errors.New("offline")
			}
			b, _ := json.Marshal(args)
			serve, err := peer.Serve(ctx, b)
			if err != nil {
				return nil, err
			}
			local, remote := net.Pipe()
			go func() { defer remote.Close(); serve(remote) }()
			return local, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		if id == "a" {
			if err = m.AddBuiltin(raw); err != nil {
				t.Fatal(err)
			}
		} // B must fetch the package over the mesh protocol.
		mu.Lock()
		peers[id] = m
		mu.Unlock()
		if err = m.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Close)
	}
	mu.Lock()
	deployments = []topology.PluginDeployment{{ID: "monitor", Digest: Sum(raw), Enabled: true}}
	mu.Unlock()
	for _, id := range []string{"a", "b"} {
		m := peers[id]
		eventually(t, func() bool { v := m.Local(context.Background()); return len(v.Resources) == 1 && !v.Resources[0].Stale })
	}
	for _, id := range []string{"a", "b"} {
		view := peers[id].Query(context.Background())
		if len(view.Nodes) != 2 {
			t.Fatalf("entry %s missing nodes: %+v", id, view)
		}
		for _, n := range view.Nodes {
			if len(n.Resources) != 1 {
				t.Fatalf("entry %s missing resource: %+v", id, n)
			}
		}
	}
	mu.Lock()
	online["b"] = false
	mu.Unlock()
	time.Sleep(1100 * time.Millisecond)
	view := peers["a"].Query(context.Background())
	if view.Nodes[1].Error == "" || !view.Nodes[1].Resources[0].Stale {
		t.Fatal("offline observation reported as live")
	}
	mu.Lock()
	online["b"] = true
	mu.Unlock()
	eventually(t, func() bool {
		return len(peers["a"].Local(context.Background()).Resources) == 1 &&
			len(peers["b"].Local(context.Background()).Resources) == 1
	})
	mu.Lock()
	deployments[0].Enabled = false
	mu.Unlock()
	eventually(t, func() bool {
		return len(peers["a"].Local(context.Background()).Resources) == 0 &&
			len(peers["b"].Local(context.Background()).Resources) == 0
	})
}

func TestUnsupportedPlatformKeepsPackageWithoutStarting(t *testing.T) {
	raw := packageBytesWithManifest(t, Manifest{
		ID: "unsupported", Name: "Unsupported", Version: "1.0.0", Build: 1, API: Protocol,
		Entry: "main.ts", OS: []string{"plan9"},
	}, "export {};")
	deployment := topology.PluginDeployment{ID: "unsupported", Digest: Sum(raw), Enabled: true}
	m, err := New(Options{
		DataDir: t.TempDir(),
		Self:    func() string { return "node-a" },
		Snapshot: func() topology.Snapshot {
			return topology.Snapshot{Nodes: []topology.Node{{ID: "node-a", Name: "A"}}}
		},
		Deployments: func() []topology.PluginDeployment {
			return []topology.PluginDeployment{deployment}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Packages.Install(raw); err != nil {
		t.Fatal(err)
	}
	if err = m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	eventually(t, func() bool {
		view := m.Local(context.Background())
		return len(view.Instances) == 1 && view.Instances[0].State == "unsupported"
	})
}
func TestTaskDeduplication(t *testing.T) {
	bun := requireBun(t)
	sdk, err := os.ReadFile("../../packages/plugin-sdk/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	source := string(sdk) + "\nlet count=0; await startPlugin(ctx => ctx.publish({key:'counter',type:'counter',name:'Counter',updatedAt:Date.now(),value:0},{increment:()=>++count},{echo:{message(ws,data){ws.send(data)}}}));"
	raw := packageBytes(t, source)
	d := topology.PluginDeployment{ID: "test", Digest: Sum(raw), Enabled: true}
	m, err := New(Options{DataDir: t.TempDir(), Bun: bun, Self: func() string { return "a" }, Snapshot: func() topology.Snapshot { return topology.Snapshot{Nodes: []topology.Node{{ID: "a"}}} }, Deployments: func() []topology.PluginDeployment { return []topology.PluginDeployment{d} }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Packages.Install(raw); err != nil {
		t.Fatal(err)
	}
	if err = m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	eventually(t, func() bool { return len(m.Local(context.Background()).Resources) == 1 })
	stream, err := m.OpenStream(context.Background(), "test/a/counter", "echo")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = stream.Write([]byte("binary-resource-channel")); err != nil {
		t.Fatal(err)
	}
	echoed := make([]byte, len("binary-resource-channel"))
	if _, err = io.ReadFull(stream, echoed); err != nil || string(echoed) != "binary-resource-channel" {
		t.Fatalf("stream failed: %q %v", echoed, err)
	}
	request := Invoke{TaskID: "task-one", ResourceID: "test/a/counter", Action: "increment"}
	for i := 0; i < 2; i++ {
		task, err := m.Invoke(context.Background(), request)
		if err != nil || task.State != "completed" || string(task.Result) != "1" {
			t.Fatalf("duplicate execution: %+v %v", task, err)
		}
	}
	request.Action = "other"
	if _, err = m.Invoke(context.Background(), request); err == nil {
		t.Fatal("task ID reused for different operation")
	}
	request.Action = "increment"
	request.TaskID = "task-two"
	task, err := m.Invoke(context.Background(), request)
	if err != nil || string(task.Result) != "2" {
		t.Fatal(task, err)
	}
}

func TestFailedActivationRollsBackWithoutChangingIntent(t *testing.T) {
	bun := requireBun(t)
	sdk, err := os.ReadFile("../../packages/plugin-sdk/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	good := packageBytes(t, string(sdk)+"\nawait startPlugin(ctx=>ctx.publish({key:'counter',type:'counter',name:'Working',updatedAt:Date.now(),value:1}));")
	bad := packageBytes(t, "throw new Error('activation failed');")
	var mu sync.RWMutex
	desired := topology.PluginDeployment{ID: "test", Digest: Sum(good), Enabled: true}
	m, err := New(Options{DataDir: t.TempDir(), Bun: bun, Self: func() string { return "a" }, Snapshot: func() topology.Snapshot { return topology.Snapshot{Nodes: []topology.Node{{ID: "a"}}} }, Deployments: func() []topology.PluginDeployment {
		mu.RLock()
		defer mu.RUnlock()
		return []topology.PluginDeployment{desired}
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{good, bad} {
		if _, err = m.Packages.Install(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	eventually(t, func() bool { _, err := os.Stat(m.activationPath("a", "test")); return err == nil })
	mu.Lock()
	desired.Digest = Sum(bad)
	mu.Unlock()
	eventually(t, func() bool {
		v := m.Local(context.Background())
		return len(v.Instances) == 1 && v.Instances[0].RolledBack && v.Instances[0].State == "active" && len(v.Resources) == 1
	})
	mu.RLock()
	unchanged := desired.Digest == Sum(bad)
	mu.RUnlock()
	if !unchanged {
		t.Fatal("rollback overwrote distributed intent")
	}
	instance := m.Local(context.Background()).Instances[0]
	if instance.Digest != Sum(good) || instance.DesiredDigest != Sum(bad) {
		t.Fatal("desired and actual version not distinguished")
	}
}
func TestPauseDisposesExecutor(t *testing.T) {
	bun := requireBun(t)
	sdk, err := os.ReadFile("../../packages/plugin-sdk/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	raw := packageBytes(t, string(sdk)+"\nawait startPlugin(ctx=>{ctx.publish({key:'counter',type:'counter',name:'Working',updatedAt:Date.now(),value:1});ctx.onDispose(()=>Bun.write(ctx.dataDir+'/disposed','yes'));});")
	d := topology.PluginDeployment{ID: "test", Digest: Sum(raw), Enabled: true}
	m, err := New(Options{DataDir: t.TempDir(), Bun: bun, Self: func() string { return "a" }, Snapshot: func() topology.Snapshot { return topology.Snapshot{Nodes: []topology.Node{{ID: "a"}}} }, Deployments: func() []topology.PluginDeployment { return []topology.PluginDeployment{d} }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Packages.Install(raw); err != nil {
		t.Fatal(err)
	}
	if err = m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	eventually(t, func() bool { return len(m.Local(context.Background()).Resources) == 1 })
	m.Pause()
	if len(m.Local(context.Background()).Resources) != 0 {
		t.Fatal("paused executor still publishes")
	}
	if runtime.GOOS != "windows" {
		if _, err = os.Stat(filepath.Join(m.opts.DataDir, "plugins", "data", "a", "test", "disposed")); err != nil {
			t.Fatal("graceful disposal did not run", err)
		}
	}
}
