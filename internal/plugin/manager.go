package plugin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

const ServiceName = "portrait.plugins.v1"

type Options struct {
	DataDir     string
	Bun         string
	Self        func() string
	Snapshot    func() topology.Snapshot
	Deployments func() []topology.PluginDeployment
	Dial        func(context.Context, string, any) (net.Conn, error)
}
type Manager struct {
	opts        Options
	Packages    *Packages
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	mu          sync.RWMutex
	reconcileMu sync.Mutex
	paused      atomic.Bool
	fetchCancel context.CancelFunc
	runners     map[string]*runner
	builtins    map[string]string
	scope       string
	cache       map[string]NodeView
	queryMu     sync.Mutex
	cached      View
	cachedAt    time.Time
	tasksMu     sync.Mutex
	taskLocks   map[string]*taskLock
	server      *http.Server
	listener    net.Listener
}

func New(opts Options) (*Manager, error) {
	ps, err := OpenPackages(filepath.Join(opts.DataDir, "plugins", "packages"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{opts: opts, Packages: ps, ctx: ctx, cancel: cancel, done: make(chan struct{}), runners: map[string]*runner{}, builtins: map[string]string{}, cache: map[string]NodeView{}, taskLocks: map[string]*taskLock{}}, nil
}
func (m *Manager) AddBuiltin(raw []byte) error {
	p, err := m.Packages.Install(raw)
	if err != nil {
		return err
	}
	if _, exists := m.builtins[p.Manifest.ID]; exists {
		return errors.New("duplicate builtin plugin " + p.Manifest.ID)
	}
	m.builtins[p.Manifest.ID] = p.Digest
	return nil
}
func (m *Manager) Deployments() []topology.PluginDeployment {
	return m.opts.Deployments()
}

// BuiltinPackages are release candidates bundled by the composition root.
// Their presence never creates deployment intent.
func (m *Manager) BuiltinPackages() []Package {
	out := make([]Package, 0, len(m.builtins))
	for _, digest := range m.builtins {
		if p, err := m.Packages.Get(digest); err == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out
}
func (m *Manager) Start() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	m.listener = ln
	m.server = &http.Server{Handler: http.HandlerFunc(m.hostAPI), ReadHeaderTimeout: 5 * time.Second}
	go m.server.Serve(ln)
	go func() {
		defer close(m.done)
		defer m.stopAll()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			m.reconcile()
			select {
			case <-m.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}
func (m *Manager) Close() {
	if m.listener != nil {
		m.Pause()
	}
	m.cancel()
	if m.server != nil {
		m.server.Close()
	}
	if m.listener != nil {
		<-m.done
	}
}
func (m *Manager) stopAll() {
	m.mu.Lock()
	rs := m.runners
	m.runners = map[string]*runner{}
	m.mu.Unlock()
	for _, r := range stopOrder(rs) {
		r.stop()
	}
}
func (m *Manager) reconcile() {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	if m.paused.Load() {
		return
	}
	fetchCtx, cancelFetch := context.WithCancel(m.ctx)
	m.mu.Lock()
	m.fetchCancel = cancelFetch
	m.mu.Unlock()
	defer func() { cancelFetch(); m.mu.Lock(); m.fetchCancel = nil; m.mu.Unlock() }()
	if m.paused.Load() {
		return
	}
	self := m.opts.Self()
	if self == "" {
		return
	}
	m.mu.RLock()
	oldScope := m.scope
	m.mu.RUnlock()
	if oldScope != self {
		m.stopAll()
		m.mu.Lock()
		m.scope = self
		m.cache = map[string]NodeView{}
		m.mu.Unlock()
		m.queryMu.Lock()
		m.cachedAt = time.Time{}
		m.queryMu.Unlock()
	}
	ds := m.Deployments()
	wanted := map[string]topology.PluginDeployment{}
	for _, d := range ds {
		if d.Matches() {
			wanted[d.ID] = d
		}
	}
	m.mu.Lock()
	stopping := map[string]*runner{}
	for id, r := range m.runners {
		d, ok := wanted[id]
		if !ok || r.deployment.Digest != d.Digest || !bytes.Equal(r.deployment.Config, d.Config) {
			stopping[id] = r
		}
	}
	for changed := true; changed; {
		changed = false
		for id, r := range m.runners {
			if stopping[id] != nil {
				continue
			}
			for _, dependency := range r.pkg.Manifest.Requires {
				parent := m.runners[dependency]
				active := false
				if parent != nil {
					parent.mu.RLock()
					active = parent.status.State == "active"
					parent.mu.RUnlock()
				}
				if !active || stopping[dependency] != nil {
					stopping[id] = r
					changed = true
					break
				}
			}
		}
	}
	for id := range stopping {
		delete(m.runners, id)
	}
	m.mu.Unlock()
	for _, r := range stopOrder(stopping) {
		r.stop()
	}
	for _, d := range ds {
		if d.Removed {
			continue
		}
		if m.paused.Load() || fetchCtx.Err() != nil {
			return
		}
		// Every member caches installed applications, including paused and
		// unsupported ones. Such members can serve pages and packages to peers.
		p, err := m.Ensure(fetchCtx, d.Digest)
		if err != nil || p.Manifest.ID != d.ID {
			continue
		}
		if !d.Matches() {
			continue
		}
		m.mu.RLock()
		r := m.runners[d.ID]
		m.mu.RUnlock()
		if r != nil {
			r.mu.RLock()
			failed := r.status.State == "failed"
			r.mu.RUnlock()
			if failed && r.previous != nil && r.pkg.Digest == d.Digest {
				if previous, err := m.Packages.Get(r.previous.Digest); err == nil {
					if err := atomicJSON(m.activationPath(self, d.ID), *r.previous); err != nil {
						r.log("could not persist rollback: " + err.Error())
					}
					fallback := newRunner(m, d, previous, self)
					fallback.executionConfig = r.previous.Config
					fallback.previous = nil
					fallback.log("activation failed; restored last healthy version: " + r.previous.Digest)
					r.stop()
					m.mu.Lock()
					m.runners[d.ID] = fallback
					m.mu.Unlock()
					go fallback.run()
				}
			}
			continue
		}
		if m.paused.Load() || fetchCtx.Err() != nil {
			return
		}

		if !m.dependenciesActive(p.Manifest.Requires) {
			continue
		}
		r = newRunner(m, d, p, self)
		m.mu.Lock()
		m.runners[d.ID] = r
		m.mu.Unlock()
		go r.run()
	}
}
func (m *Manager) Ensure(ctx context.Context, digest string) (Package, error) {
	ctx, cancelBudget := context.WithTimeout(ctx, 10*time.Second)
	defer cancelBudget()
	if p, err := m.Packages.Get(digest); err == nil {
		return p, nil
	}
	for _, n := range m.opts.Snapshot().Nodes {
		if n.ID == m.opts.Self() {
			continue
		}
		if ctx.Err() != nil {
			return Package{}, ctx.Err()
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		conn, err := m.opts.Dial(cctx, n.ID, map[string]string{"op": "package", "digest": digest})
		if err == nil {
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			stop := context.AfterFunc(cctx, func() { conn.Close() })
			b, e := io.ReadAll(io.LimitReader(conn, MaxPackage+1))
			stop()
			conn.Close()
			if e == nil && Sum(b) == digest {
				cancel()
				return m.Packages.Install(b)
			}
		}
		cancel()
	}
	return Package{}, errors.New("package unavailable from current peers")
}
func (m *Manager) Local(ctx context.Context) NodeView {
	self := m.opts.Self()
	out := NodeView{Platform: runtime.GOOS, Arch: runtime.GOARCH, Node: self, ObservedAt: time.Now().UnixMilli(), Instances: []Instance{}, Resources: []Resource{}}
	for _, n := range m.opts.Snapshot().Nodes {
		if n.ID == self {
			out.Name = n.Name
		}
	}
	m.mu.RLock()
	rs := make(map[string]*runner, len(m.runners))
	for k, v := range m.runners {
		rs[k] = v
	}
	m.mu.RUnlock()
	for _, d := range m.Deployments() {
		if r := rs[d.ID]; r != nil && r.node == self {
			s, resources := r.snapshot(ctx)
			out.Instances = append(out.Instances, s)
			out.Resources = append(out.Resources, resources...)
		} else {
			state := "disabled"
			if d.Removed {
				state = "uninstalled"
			}
			why := ""
			if d.Matches() {
				state = "pending"
				why = "waiting for package, dependencies or executor"
				if p, err := m.Packages.Get(d.Digest); err == nil && len(p.Manifest.Requires) > 0 {
					why = "waiting for local dependencies: " + strings.Join(p.Manifest.Requires, ", ")
				}
			}
			out.Instances = append(out.Instances, Instance{Plugin: d.ID, Node: self, Digest: d.Digest, State: state, Error: why})
		}
	}
	return out
}

// Query performs bounded parallel fan-out and retains explicitly stale observations.
// The cache is shared by every viewer at this entry node, never authoritative.
func (m *Manager) Query(ctx context.Context) View {
	m.queryMu.Lock()
	defer m.queryMu.Unlock()
	if time.Since(m.cachedAt) < time.Second {
		return m.cached
	}
	nodes := m.opts.Snapshot().Nodes
	results := make(chan NodeView, len(nodes))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Add(1)
		go func(n topology.Node) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			v := NodeView{Node: n.ID, Name: n.Name, Instances: []Instance{}, Resources: []Resource{}}
			if n.ID == m.opts.Self() {
				v = m.Local(cctx)
			} else {
				c, err := m.opts.Dial(cctx, n.ID, map[string]string{"op": "snapshot"})
				if err == nil {
					c.SetDeadline(time.Now().Add(2500 * time.Millisecond))
					stop := context.AfterFunc(cctx, func() { c.Close() })
					err = json.NewDecoder(io.LimitReader(c, 4<<20)).Decode(&v)
					stop()
					c.Close()
				}
				if err != nil {
					m.mu.RLock()
					cached, ok := m.cache[n.ID]
					m.mu.RUnlock()
					if ok {
						v = cached
						v.Resources = slices.Clone(cached.Resources)
						v.Instances = slices.Clone(cached.Instances)
					}
					v.Error = "node unavailable"
					for i := range v.Resources {
						v.Resources[i].Stale = true
					}
				}
				v.Node = n.ID
				v.Name = n.Name
				// A peer may only report resources that it owns.
				clean := v.Resources[:0]
				for _, r := range v.Resources {
					if r.Node == n.ID && r.ID == resourceID(r.Plugin, n.ID, r.Key) {
						clean = append(clean, r)
					}
				}
				v.Resources = clean
			}
			if v.Error == "" {
				m.mu.Lock()
				m.cache[n.ID] = v
				m.mu.Unlock()
			}
			results <- v
		}(n)
	}
	wg.Wait()
	close(results)
	out := View{Nodes: []NodeView{}}
	for v := range results {
		out.Nodes = append(out.Nodes, v)
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].Node < out.Nodes[j].Node })
	m.cached = out
	m.cachedAt = time.Now()
	return out
}

// Serve handles an authenticated mesh service stream. It never executes a package
// or changes deployment intent in response to a mere package transfer.
func (m *Manager) Serve(ctx context.Context, args json.RawMessage) (func(net.Conn), error) {
	var req struct {
		Op       string `json:"op"`
		ID       string `json:"id"`
		Resource string `json:"resource"`
		Channel  string `json:"channel"`
		Digest   string `json:"digest"`
		Invoke   Invoke `json:"invoke"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, err
	}
	switch req.Op {
	case "stream":
		_, node, _, err := splitResource(req.Resource)
		if err != nil || node != m.opts.Self() {
			return nil, errors.New("stream resource is not local")
		}
		if !validID.MatchString(req.Channel) {
			return nil, errors.New("invalid stream channel")
		}
		return func(c net.Conn) {
			backend, err := m.OpenStream(ctx, req.Resource, req.Channel)
			if err != nil {
				return
			}
			relay(ctx, c, backend)
		}, nil
	case "package":
		b, err := m.Packages.Bytes(req.Digest)
		if err != nil {
			return nil, err
		}
		return func(c net.Conn) {
			c.SetWriteDeadline(time.Now().Add(15 * time.Second))
			_, _ = io.Copy(c, bytes.NewReader(b))
		}, nil
	case "snapshot":
		return func(c net.Conn) {
			c.SetDeadline(time.Now().Add(5 * time.Second))
			json.NewEncoder(c).Encode(m.Local(ctx))
		}, nil
	case "task":
		return func(c net.Conn) {
			c.SetDeadline(time.Now().Add(5 * time.Second))
			task, err := m.localTask(req.ID)
			if err != nil {
				task = Task{ID: req.ID, State: "unknown", Error: err.Error()}
			}
			json.NewEncoder(c).Encode(task)
		}, nil
	case "invoke":
		return func(c net.Conn) {
			c.SetDeadline(time.Now().Add(35 * time.Second))
			t, err := m.invokeLocal(ctx, req.Invoke)
			if err != nil {
				t = Task{ID: req.Invoke.TaskID, State: "rejected", Error: err.Error()}
			}
			json.NewEncoder(c).Encode(t)
		}, nil
	default:
		return nil, errors.New("unknown plugin service operation")
	}
}
func resourceID(plugin, node, key string) string { return plugin + "/" + node + "/" + key }
func splitResource(id string) (string, string, string, error) {
	p := strings.SplitN(id, "/", 3)
	if len(p) != 3 || !validID.MatchString(p[0]) || p[1] == "" || !validID.MatchString(p[2]) {
		return "", "", "", errors.New("invalid resource ID")
	}
	return p[0], p[1], p[2], nil
}
func (m *Manager) Invoke(ctx context.Context, req Invoke) (Task, error) {
	_, node, _, err := splitResource(req.ResourceID)
	if err != nil {
		return Task{}, err
	}
	if node == m.opts.Self() {
		return m.invokeLocal(ctx, req)
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	c, err := m.opts.Dial(ctx, node, map[string]any{"op": "invoke", "invoke": req})
	if err != nil {
		return Task{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(35 * time.Second))
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	var t Task
	err = json.NewDecoder(io.LimitReader(c, 1<<20)).Decode(&t)
	return t, err
}
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func (m *Manager) hostAPI(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	m.mu.RLock()
	var found *runner
	for _, p := range m.runners {
		if p.token == token {
			found = p
			break
		}
	}
	m.mu.RUnlock()
	if found == nil || found.node != m.opts.Self() || r.Header.Get("Origin") != "" {
		http.Error(w, "unauthorized", 401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" && r.URL.Path == "/resources" && slices.Contains(found.pkg.Manifest.Permissions, "resources:read") {
		json.NewEncoder(w).Encode(ResourceView(m.Query(r.Context())))
		return
	}
	if r.Method == "POST" && r.URL.Path == "/invoke" && slices.Contains(found.pkg.Manifest.Permissions, "resources:invoke") {
		var req Invoke
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		task, err := m.Invoke(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		json.NewEncoder(w).Encode(task)
		return
	}
	http.Error(w, "permission denied", 403)
}

// invokeLocal persists the intention before crossing the process boundary.
// A surviving running record is indeterminate after a restart and is never replayed.
func (m *Manager) invokeLocal(ctx context.Context, req Invoke) (Task, error) {
	plugin, node, key, err := splitResource(req.ResourceID)
	if err != nil || node != m.opts.Self() {
		return Task{}, errors.New("resource is not local")
	}
	if !validID.MatchString(req.TaskID) || !validID.MatchString(req.Action) || len(req.Input) > 65536 {
		return Task{}, errors.New("invalid task ID, action or input")
	}
	lockKey := node + "/" + req.TaskID
	unlock := m.lockTask(lockKey)
	defer unlock()
	dir := filepath.Join(m.opts.DataDir, "plugins", "tasks", node)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return Task{}, err
	}
	file := filepath.Join(dir, req.TaskID+".json")
	if b, e := os.ReadFile(file); e == nil {
		var t Task
		if e = json.Unmarshal(b, &t); e != nil {
			return Task{}, e
		}
		old, _ := json.Marshal(t.Request)
		next, _ := json.Marshal(req)
		if !bytes.Equal(old, next) {
			return Task{}, errors.New("task ID already used with a different request")
		}
		if t.State == "running" {
			t.State = "indeterminate"
			t.Error = "executor interrupted; inspect resource before issuing a new task"
		}
		return t, nil
	} else if !os.IsNotExist(e) {
		return Task{}, e
	}
	m.mu.RLock()
	runner := m.runners[plugin]
	m.mu.RUnlock()
	if runner == nil {
		return Task{}, errors.New("plugin is not running")
	}
	t := Task{ID: req.TaskID, State: "running", Request: req}
	save := func() error { return atomicJSON(file, t) }
	if err = save(); err != nil {
		return Task{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	err = runner.call(callCtx, "/invoke", map[string]any{"key": key, "action": req.Action, "input": req.Input, "taskId": req.TaskID}, &reply)
	if err != nil {
		t.State = "indeterminate"
		t.Error = err.Error()
	} else if reply.Error != "" {
		t.State = "failed"
		t.Error = reply.Error
	} else {
		t.State = "completed"
		t.Result = reply.Result
	}
	if err = save(); err != nil {
		return Task{}, err
	}
	return t, nil
}

// Pause fences every old-network executor before the identity/network is changed.
func (m *Manager) Pause() {
	m.paused.Store(true)
	m.mu.RLock()
	cancelFetch := m.fetchCancel
	m.mu.RUnlock()
	if cancelFetch != nil {
		cancelFetch()
	}
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	m.stopAll()
	m.queryMu.Lock()
	defer m.queryMu.Unlock()
	m.mu.Lock()
	m.cache = map[string]NodeView{}
	m.mu.Unlock()
	m.cached = View{}
	m.cachedAt = time.Time{}
}
func (m *Manager) Resume() { m.reconcileMu.Lock(); m.paused.Store(false); m.reconcileMu.Unlock() }
func (m *Manager) dependenciesActive(ids []string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range ids {
		r := m.runners[id]
		if r == nil {
			return false
		}
		r.mu.RLock()
		active := r.status.State == "active"
		r.mu.RUnlock()
		if !active {
			return false
		}
	}
	return true
}

func (m *Manager) Task(ctx context.Context, node, id string) (Task, error) {
	if node == m.opts.Self() {
		return m.localTask(id)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := m.opts.Dial(ctx, node, map[string]string{"op": "task", "id": id})
	if err != nil {
		return Task{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	var task Task
	err = json.NewDecoder(io.LimitReader(c, 1<<20)).Decode(&task)
	return task, err
}

func (m *Manager) PagePackage(digest, permission string) (Package, error) {
	p, err := m.Packages.Get(digest)
	if err != nil {
		return Package{}, err
	}
	enabled := false
	for _, d := range m.Deployments() {
		if d.Digest == digest && d.Enabled {
			enabled = true
			break
		}
	}
	if !enabled {
		return Package{}, errors.New("plugin deployment is disabled or has changed")
	}
	if permission != "" && !slices.Contains(p.Manifest.Permissions, permission) {
		return Package{}, errors.New("plugin permission denied")
	}
	return p, nil
}

// ResourceView omits executor logs, which belong to administration rather than
// resource discovery. Copies prevent view-specific filtering from mutating cache.
func ResourceView(view View) View {
	out := View{Nodes: make([]NodeView, len(view.Nodes))}
	for i, node := range view.Nodes {
		out.Nodes[i] = node
		out.Nodes[i].Instances = slices.Clone(node.Instances)
		for j := range out.Nodes[i].Instances {
			out.Nodes[i].Instances[j].Logs = nil
		}
	}
	return out
}

// Consumers are disposed before the providers they depend on.
func stopOrder(rs map[string]*runner) []*runner {
	ids := make([]string, 0, len(rs))
	for id := range rs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	seen := map[string]bool{}
	out := []*runner{}
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, other := range ids {
			if slices.Contains(rs[other].pkg.Manifest.Requires, id) {
				visit(other)
			}
		}
		out = append(out, rs[id])
	}
	for _, id := range ids {
		visit(id)
	}
	return out
}
