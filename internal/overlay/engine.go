package overlay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

// StreamTransport provides authenticated multiplexed streams over the unified
// transport layer.
type StreamTransport interface {
	AcceptStream() (peerID string, stream net.Conn, err error)
	OpenStream(ctx context.Context, peerID string) (net.Conn, error)
	ConnectedPeers() []string
}

// Options configures an Engine.
type Options struct {
	SelfNodeID string
	Transport  StreamTransport
}

// Engine is the mesh overlay router and forwarding dataplane.
type Engine struct {
	self      atomic.Value
	transport StreamTransport

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	closeOnce sync.Once
	closeErr  error
	applyMu   sync.Mutex

	snapMu sync.RWMutex
	nodes  map[string]topology.Node
	ports  map[string]topology.Port
	wires  []topology.Wire

	statusMu sync.RWMutex
	running  bool
	lastErr  string

	listenerMu sync.Mutex
	listeners  map[string]*wireListener

	statsMu sync.Mutex
	stats   map[string]*wireCounter

	connMu   sync.Mutex
	conns    map[net.Conn]struct{}
	connDone bool

	servicesMu sync.RWMutex
	services   map[string]ServiceHandler

	taskMu   sync.Mutex
	taskDone bool
	taskWG   sync.WaitGroup
}

// New creates an Engine and starts its accept loop.
func New(opts Options) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		transport: opts.Transport,
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
		listeners: make(map[string]*wireListener),
		stats:     make(map[string]*wireCounter),
		conns:     make(map[net.Conn]struct{}),
	}
	e.self.Store(opts.SelfNodeID)
	if e.transport != nil {
		go e.acceptLoop()
	}
	return e
}

func (e *Engine) selfNodeID() string {
	id, _ := e.self.Load().(string)
	return id
}

func (e *Engine) setSelfNodeID(id string) {
	if id != "" && e.selfNodeID() == "" {
		e.self.Store(id)
	}
}

func (e *Engine) acceptLoop() {
	for {
		peerID, stream, err := e.transport.AcceptStream()
		if err != nil {
			if stream != nil {
				_ = stream.Close()
			}
			select {
			case <-e.done:
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		if stream == nil || peerID == "" || peerID == e.selfNodeID() {
			if stream != nil {
				_ = stream.Close()
			}
			continue
		}
		if !e.spawn(func() { e.handleRequest(stream) }) {
			_ = stream.Close()
			return
		}
	}
}

// Apply reconciles peers and wire listeners against a topology snapshot.
func (e *Engine) Apply(snap topology.Snapshot) error {
	e.applyMu.Lock()
	defer e.applyMu.Unlock()
	if e.isClosed() {
		return errors.New("overlay: engine is closed")
	}
	e.setSelfNodeID(snap.SelfID)
	nodes := make(map[string]topology.Node, len(snap.Nodes))
	for _, node := range snap.Nodes {
		nodes[node.ID] = node
	}
	ports := make(map[string]topology.Port, len(snap.Ports))
	for _, port := range snap.Ports {
		ports[port.ID] = port
	}
	wires := append([]topology.Wire(nil), snap.Wires...)

	e.snapMu.Lock()
	e.nodes = nodes
	e.ports = ports
	e.wires = wires
	e.snapMu.Unlock()

	e.syncStats(wires)
	errs := e.reconcileListeners(nodes, ports, wires)

	if !e.isClosed() {
		e.statusMu.Lock()
		e.running = true
		if len(errs) == 0 {
			e.lastErr = ""
		} else {
			e.lastErr = errors.Join(errs...).Error()
		}
		e.statusMu.Unlock()
	}
	return errors.Join(errs...)
}

func (e *Engine) node(id string) (topology.Node, bool) {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	node, ok := e.nodes[id]
	return node, ok
}

func (e *Engine) port(id string) (topology.Port, bool) {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	port, ok := e.ports[id]
	return port, ok
}

func (e *Engine) isConnected(peerID string) bool {
	if e.transport == nil || peerID == "" {
		return false
	}
	for _, id := range e.transport.ConnectedPeers() {
		if id == peerID {
			return true
		}
	}
	return false
}

// DialNode dials an address through the mesh, optionally forcing a route.
func (e *Engine) DialNode(ctx context.Context, nodeID string, via []string, network, address string) (net.Conn, error) {
	return e.dialNode(ctx, nodeID, via, network, address, "")
}

// dialNode opens a stream to address on nodeID and records the outcome on the
// wire so the UI can show why a forward is not working.
func (e *Engine) dialNode(ctx context.Context, nodeID string, via []string, network, address, wireID string) (net.Conn, error) {
	conn, err := e.dialNodeRaw(ctx, nodeID, via, network, address, wireID)
	if wireID != "" {
		e.counterFor(wireID).setError(err)
	}
	return conn, err
}

func (e *Engine) dialNodeRaw(ctx context.Context, nodeID string, via []string, network, address, wireID string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.isClosed() {
		return nil, errors.New("overlay: engine is closed")
	}
	if nodeID == "" {
		return nil, errors.New("overlay: empty target node")
	}
	if network != "tcp" && network != "udp" {
		return nil, fmt.Errorf("overlay: unsupported network %q", network)
	}
	if address == "" {
		return nil, errors.New("overlay: empty target address")
	}
	ctx, cancel := withDefaultTimeout(ctx, 15*time.Second)
	defer cancel()

	if nodeID == e.selfNodeID() {
		dialer := net.Dialer{Timeout: timeoutFromContext(ctx, 15*time.Second)}
		return dialer.DialContext(ctx, network, address)
	}
	path := e.cleanPath(via, nodeID)
	if len(path) == 0 {
		return nil, errors.New("overlay: empty route")
	}
	if _, ok := e.node(nodeID); !ok && !e.isConnected(nodeID) {
		return nil, fmt.Errorf("overlay: unknown target node %s", nodeID)
	}
	req := requestHeader{
		Network: network,
		Address: address,
		Wire:    wireID,
	}
	conn, err := e.sendPath(ctx, path, 0, req)
	if err != nil {
		return nil, err
	}
	if network == "udp" {
		return &framedUDPConn{Conn: conn}, nil
	}
	return conn, nil
}

func (e *Engine) cleanPath(via []string, nodeID string) []string {
	out := make([]string, 0, len(via)+1)
	seen := make(map[string]struct{}, len(via)+1)
	for _, id := range append(append([]string(nil), via...), nodeID) {
		if id == "" || id == e.selfNodeID() {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// Status reports whether the engine has applied a snapshot and its last error.
func (e *Engine) Status() (running bool, lastErr string) {
	e.statusMu.RLock()
	defer e.statusMu.RUnlock()
	return e.running, e.lastErr
}

// CollectWireStats returns cumulative byte counts and rates since the prior call.
func (e *Engine) CollectWireStats() map[string]topology.WireTraffic {
	e.statsMu.Lock()
	defer e.statsMu.Unlock()
	now := time.Now()
	out := make(map[string]topology.WireTraffic, len(e.stats))
	for id, counter := range e.stats {
		up := counter.up.Load()
		down := counter.down.Load()
		var upRate, downRate int64
		if !counter.lastAt.IsZero() {
			elapsed := now.Sub(counter.lastAt).Seconds()
			if elapsed > 0 {
				upRate = int64(float64(up-counter.lastUp) / elapsed)
				downRate = int64(float64(down-counter.lastDown) / elapsed)
			}
		}
		counter.lastUp = up
		counter.lastDown = down
		counter.lastAt = now
		lastErr, errAt := counter.lastError()
		out[id] = topology.WireTraffic{
			UplinkBytes:     up,
			DownlinkBytes:   down,
			UplinkRateBps:   upRate,
			DownlinkRateBps: downRate,
			LastError:       lastErr,
			LastErrorUnix:   errAt,
		}
	}
	return out
}

// Close stops all listeners and active forwarded connections.
func (e *Engine) Close() error {
	e.closeOnce.Do(func() {
		e.cancel()
		close(e.done)

		e.taskMu.Lock()
		e.taskDone = true
		e.taskMu.Unlock()

		e.closeAllListeners()
		e.closeAllConns()
		e.taskWG.Wait()

		e.statusMu.Lock()
		e.running = false
		e.statusMu.Unlock()
	})
	return e.closeErr
}

func (e *Engine) isClosed() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

func (e *Engine) spawn(fn func()) bool {
	e.taskMu.Lock()
	if e.taskDone {
		e.taskMu.Unlock()
		return false
	}
	e.taskWG.Add(1)
	e.taskMu.Unlock()
	go func() {
		defer e.taskWG.Done()
		fn()
	}()
	return true
}

func (e *Engine) trackConn(conn net.Conn) bool {
	e.connMu.Lock()
	defer e.connMu.Unlock()
	if e.connDone {
		_ = conn.Close()
		return false
	}
	e.conns[conn] = struct{}{}
	return true
}

func (e *Engine) untrackConn(conn net.Conn) {
	e.connMu.Lock()
	delete(e.conns, conn)
	e.connMu.Unlock()
}

func (e *Engine) closeAllConns() {
	e.connMu.Lock()
	e.connDone = true
	conns := make([]net.Conn, 0, len(e.conns))
	for conn := range e.conns {
		conns = append(conns, conn)
	}
	e.conns = make(map[net.Conn]struct{})
	e.connMu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func withDefaultTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

func timeoutFromContext(ctx context.Context, fallback time.Duration) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return fallback
	}
	d := time.Until(deadline)
	if d <= 0 {
		return time.Millisecond
	}
	return d
}
