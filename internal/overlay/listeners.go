package overlay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

type connCounter struct {
	up       atomic.Int64
	down     atomic.Int64
	lastUp   int64
	lastDown int64
	lastAt   time.Time

	errMu sync.Mutex
	err   string
	errAt int64
}

func (c *connCounter) setError(err error) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if err == nil {
		c.err, c.errAt = "", 0
		return
	}
	c.err, c.errAt = err.Error(), time.Now().Unix()
}

func (c *connCounter) lastError() (string, int64) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err, c.errAt
}

// listenerSpec is everything a running listener depends on; a change to any
// field restarts the listener.
type listenerSpec struct {
	protocol     topology.MeshTransport
	connID       string
	mode         topology.ConnectionMode
	addr         string
	targetNodeID string
	targetAddr   string
	via          []string
}

func (s listenerSpec) equal(other listenerSpec) bool {
	return s.connID == other.connID && s.protocol == other.protocol &&
		s.mode == other.mode &&
		s.addr == other.addr &&
		s.targetNodeID == other.targetNodeID &&
		s.targetAddr == other.targetAddr &&
		slices.Equal(s.via, other.via)
}

type connListener struct {
	spec listenerSpec
	ln   net.Listener
	stop chan struct{}
	once sync.Once
}

func (e *Engine) reconcileListeners(conns []topology.Connection) []error {
	desired, errs := e.desiredListeners(conns)

	e.listenerMu.Lock()
	var obsolete []*connListener
	for id, listener := range e.listeners {
		next, keep := desired[id]
		if keep && listener.spec.equal(next) {
			continue
		}
		obsolete = append(obsolete, listener)
		delete(e.listeners, id)
	}
	starts := make([]listenerSpec, 0, len(desired))
	for id, spec := range desired {
		if _, ok := e.listeners[id]; !ok {
			starts = append(starts, spec)
		}
	}
	e.listenerMu.Unlock()

	for _, listener := range obsolete {
		_ = listener.close()
	}

	sort.Slice(starts, func(i, j int) bool { return starts[i].connID < starts[j].connID })
	for _, spec := range starts {
		listener, err := e.startListener(spec)
		e.counterFor(spec.connID).setError(err)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		e.listenerMu.Lock()
		if e.isClosed() {
			e.listenerMu.Unlock()
			_ = listener.close()
			continue
		}
		e.listeners[spec.connID] = listener
		e.listenerMu.Unlock()
	}
	return errs
}

// desiredListeners returns one listener per enabled connection that listens
// on this node. conns must be sorted by ID so address conflicts resolve the
// same way on every apply.
func (e *Engine) desiredListeners(conns []topology.Connection) (map[string]listenerSpec, []error) {
	var errs []error
	desired := make(map[string]listenerSpec)
	claimed := make(map[string]string)
	for _, conn := range conns {
		if !conn.Enabled || conn.ListenNodeID != e.selfNodeID() {
			continue
		}
		if err := conn.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("overlay: connection %s: %w", conn.ID, err))
			continue
		}
		if owner, ok := claimed[conn.ListenAddr]; ok {
			errs = append(errs, fmt.Errorf("overlay: listen address %s is shared by %s and %s", conn.ListenAddr, owner, conn.ID))
			continue
		}
		claimed[conn.ListenAddr] = conn.ID
		desired[conn.ID] = listenerSpec{
			protocol:     conn.MeshTransport,
			connID:       conn.ID,
			mode:         conn.Mode,
			addr:         conn.ListenAddr,
			targetNodeID: conn.TargetNodeID,
			targetAddr:   conn.TargetAddr,
			via:          slices.Clone(conn.ViaNodeIDs),
		}
	}
	return desired, errs
}

func (e *Engine) startListener(spec listenerSpec) (*connListener, error) {
	ln, err := net.Listen("tcp", spec.addr)
	if err != nil {
		return nil, fmt.Errorf("overlay: listen %s: %w", spec.addr, err)
	}
	listener := &connListener{spec: spec, ln: ln, stop: make(chan struct{})}
	if !e.spawn(func() { e.serve(listener) }) {
		_ = listener.close()
		return nil, errors.New("overlay: engine is closed")
	}
	return listener, nil
}

func (l *connListener) close() error {
	var err error
	l.once.Do(func() {
		close(l.stop)
		err = l.ln.Close()
	})
	return err
}

func (e *Engine) serve(listener *connListener) {
	for {
		conn, err := listener.ln.Accept()
		if err != nil {
			select {
			case <-listener.stop:
				return
			case <-e.done:
				return
			default:
				time.Sleep(20 * time.Millisecond)
				continue
			}
		}
		if !e.trackConn(conn) {
			continue
		}
		client := conn
		if !e.spawn(func() {
			defer e.untrackConn(client)
			defer client.Close()
			if listener.spec.mode == topology.ConnectionProxy {
				e.handleProxyConn(client, listener.spec)
				return
			}
			e.handleForwardConn(client, listener.spec)
		}) {
			_ = conn.Close()
			e.untrackConn(conn)
			return
		}
	}
}

func (e *Engine) handleForwardConn(client net.Conn, spec listenerSpec) {
	target, err := e.dialTarget(spec, spec.targetAddr)
	if err != nil {
		return
	}
	if !e.trackConn(target) {
		_ = target.Close()
		return
	}
	defer e.untrackConn(target)
	defer target.Close()
	e.relayCounted(client, target, spec.connID)
}

// dialTarget opens a TCP stream to address on the connection's target node.
func (e *Engine) dialTarget(spec listenerSpec, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	conn, err := e.dialNodeRaw(ctx, spec.targetNodeID, spec.via, "tcp", address, spec.protocol)
	e.counterFor(spec.connID).setError(err)
	return conn, err
}

func (e *Engine) relayCounted(client, target net.Conn, connID string) {
	counter := e.counterFor(connID)
	pipeBoth(client, target, &counter.up, &counter.down)
}

func (e *Engine) counterFor(connID string) *connCounter {
	e.statsMu.Lock()
	defer e.statsMu.Unlock()
	counter := e.stats[connID]
	if counter == nil {
		counter = newConnCounter()
		e.stats[connID] = counter
	}
	return counter
}

func (e *Engine) syncStats(conns []topology.Connection) {
	desired := make(map[string]struct{})
	for _, conn := range conns {
		if conn.Enabled && conn.ListenNodeID == e.selfNodeID() {
			desired[conn.ID] = struct{}{}
		}
	}
	e.statsMu.Lock()
	for id := range e.stats {
		if _, ok := desired[id]; !ok {
			delete(e.stats, id)
		}
	}
	for id := range desired {
		if e.stats[id] == nil {
			e.stats[id] = newConnCounter()
		}
	}
	e.statsMu.Unlock()
}

func newConnCounter() *connCounter {
	return &connCounter{lastAt: time.Now()}
}

func (e *Engine) closeAllListeners() {
	e.listenerMu.Lock()
	listeners := make([]*connListener, 0, len(e.listeners))
	for _, listener := range e.listeners {
		listeners = append(listeners, listener)
	}
	e.listeners = make(map[string]*connListener)
	e.listenerMu.Unlock()
	for _, listener := range listeners {
		_ = listener.close()
	}
}
