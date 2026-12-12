package overlay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

type wireCounter struct {
	up       atomic.Int64
	down     atomic.Int64
	lastUp   int64
	lastDown int64
	lastAt   time.Time

	errMu sync.Mutex
	err   string
	errAt int64
}

func (c *wireCounter) setError(err error) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if err == nil {
		c.err, c.errAt = "", 0
		return
	}
	c.err, c.errAt = err.Error(), time.Now().Unix()
}

func (c *wireCounter) lastError() (string, int64) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err, c.errAt
}

type listenerSpec struct {
	key          string
	mode         string
	network      string
	addr         string
	sourcePortID string
	wireID       string
	targetNodeID string
	targetAddr   string
	via          []string
}

func (s listenerSpec) equal(other listenerSpec) bool {
	return s.key == other.key &&
		s.mode == other.mode &&
		s.network == other.network &&
		s.addr == other.addr &&
		s.sourcePortID == other.sourcePortID &&
		s.wireID == other.wireID &&
		s.targetNodeID == other.targetNodeID &&
		s.targetAddr == other.targetAddr &&
		slices.Equal(s.via, other.via)
}

type wireListener struct {
	e       *Engine
	spec    listenerSpec
	ln      net.Listener
	pc      net.PacketConn
	stop    chan struct{}
	once    sync.Once
	flowsMu sync.Mutex
	flows   map[string]*udpFlow
}

type listenCandidate struct {
	priority     int
	wireID       string
	sourcePortID string
	addr         string
	network      string
	spec         listenerSpec
}

func (e *Engine) reconcileListeners(nodes map[string]topology.Node, ports map[string]topology.Port, wires []topology.Wire) []error {
	desired, errs := e.desiredListeners(nodes, ports, wires)

	e.listenerMu.Lock()
	var obsolete []*wireListener
	for key, listener := range e.listeners {
		next, keep := desired[key]
		if keep && listener.spec.equal(next) {
			continue
		}
		obsolete = append(obsolete, listener)
		delete(e.listeners, key)
	}
	starts := make([]listenerSpec, 0, len(desired))
	for key, spec := range desired {
		if _, ok := e.listeners[key]; !ok {
			starts = append(starts, spec)
		}
	}
	e.listenerMu.Unlock()

	for _, listener := range obsolete {
		_ = listener.close()
	}

	sort.Slice(starts, func(i, j int) bool { return starts[i].key < starts[j].key })
	for _, spec := range starts {
		listener, err := e.startListener(spec)
		if spec.wireID != "" {
			e.counterFor(spec.wireID).setError(err)
		}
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
		e.listeners[spec.key] = listener
		e.listenerMu.Unlock()
	}
	return errs
}

func (e *Engine) desiredListeners(nodes map[string]topology.Node, ports map[string]topology.Port, wires []topology.Wire) (map[string]listenerSpec, []error) {
	var errs []error
	bySource := make(map[string][]topology.Wire)
	for _, wire := range wires {
		if !wire.Enabled || wire.SourceNodeID != e.selfNodeID() {
			continue
		}
		bySource[wire.SourcePortID] = append(bySource[wire.SourcePortID], wire)
	}

	var candidates []listenCandidate
	for portID, sourceWires := range bySource {
		port, ok := ports[portID]
		if !ok {
			errs = append(errs, fmt.Errorf("overlay: source port %s not found", portID))
			continue
		}
		if port.NodeID != e.selfNodeID() && port.NodeID != "" {
			errs = append(errs, fmt.Errorf("overlay: source port %s belongs to %s", portID, port.NodeID))
			continue
		}
		if !port.Kind.CanBeSource() {
			errs = append(errs, fmt.Errorf("overlay: port %s cannot be a source", portID))
			continue
		}
		if strings.TrimSpace(port.ListenAddr) == "" {
			errs = append(errs, fmt.Errorf("overlay: port %s has no listen address", portID))
			continue
		}
		sortWires(sourceWires)

		if port.Kind == topology.PortLocalProxy {
			var chosen *topology.Wire
			for i := range sourceWires {
				if err := validateProxyWire(sourceWires[i], nodes, ports); err != nil {
					errs = append(errs, err)
					continue
				}
				chosen = &sourceWires[i]
				break
			}
			if chosen == nil {
				continue
			}
			spec := listenerSpec{
				key:          "proxy|" + port.ID,
				mode:         "proxy",
				network:      "tcp",
				addr:         port.ListenAddr,
				sourcePortID: port.ID,
			}
			candidates = append(candidates, listenCandidate{
				priority:     chosen.Priority,
				wireID:       chosen.ID,
				sourcePortID: port.ID,
				addr:         port.ListenAddr,
				network:      "tcp",
				spec:         spec,
			})
			continue
		}

		var chosen *topology.Wire
		validCount := 0
		for i := range sourceWires {
			if err := validateForwardWire(sourceWires[i], nodes, ports); err != nil {
				errs = append(errs, err)
				continue
			}
			validCount++
			if chosen == nil {
				chosen = &sourceWires[i]
			}
		}
		if validCount > 1 {
			errs = append(errs, fmt.Errorf("overlay: source port %s has %d wires; using %s", port.ID, validCount, chosen.ID))
		}
		if chosen == nil {
			continue
		}
		target := ports[chosen.TargetPortID]
		protocols, err := parseProtocols(port.Protocol)
		if err != nil {
			errs = append(errs, fmt.Errorf("overlay: port %s: %w", port.ID, err))
			continue
		}
		for _, network := range protocols {
			spec := listenerSpec{
				key:          "wire|" + port.ID + "|" + network,
				mode:         network,
				network:      network,
				addr:         port.ListenAddr,
				sourcePortID: port.ID,
				wireID:       chosen.ID,
				targetNodeID: chosen.TargetNodeID,
				targetAddr:   target.TargetAddr,
				via:          append([]string(nil), chosen.ViaNodeIDs...),
			}
			candidates = append(candidates, listenCandidate{
				priority:     chosen.Priority,
				wireID:       chosen.ID,
				sourcePortID: port.ID,
				addr:         port.ListenAddr,
				network:      network,
				spec:         spec,
			})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		if candidates[i].wireID != candidates[j].wireID {
			return candidates[i].wireID < candidates[j].wireID
		}
		if candidates[i].sourcePortID != candidates[j].sourcePortID {
			return candidates[i].sourcePortID < candidates[j].sourcePortID
		}
		return candidates[i].network < candidates[j].network
	})
	claimed := make(map[string]string)
	desired := make(map[string]listenerSpec)
	for _, candidate := range candidates {
		claim := candidate.addr + "|" + candidate.network
		if owner, ok := claimed[claim]; ok {
			errs = append(errs, fmt.Errorf("overlay: listen address %s is shared by %s and %s", candidate.addr, owner, candidate.wireID))
			continue
		}
		claimed[claim] = candidate.wireID
		desired[candidate.spec.key] = candidate.spec
	}
	return desired, errs
}

func sortWires(wires []topology.Wire) {
	sort.SliceStable(wires, func(i, j int) bool {
		if wires[i].Priority != wires[j].Priority {
			return wires[i].Priority < wires[j].Priority
		}
		return wires[i].ID < wires[j].ID
	})
}

func validateForwardWire(wire topology.Wire, nodes map[string]topology.Node, ports map[string]topology.Port) error {
	if wire.TargetNodeID == "" {
		return fmt.Errorf("overlay: wire %s has no target node", wire.ID)
	}
	if _, ok := nodes[wire.TargetNodeID]; !ok {
		return fmt.Errorf("overlay: wire %s target node %s not found", wire.ID, wire.TargetNodeID)
	}
	target, ok := ports[wire.TargetPortID]
	if !ok {
		return fmt.Errorf("overlay: wire %s target port %s not found", wire.ID, wire.TargetPortID)
	}
	if target.Kind != topology.PortLocalService {
		return fmt.Errorf("overlay: wire %s target must be a local service", wire.ID)
	}
	if strings.TrimSpace(target.TargetAddr) == "" {
		return fmt.Errorf("overlay: wire %s target has no address", wire.ID)
	}
	return nil
}

func validateProxyWire(wire topology.Wire, nodes map[string]topology.Node, ports map[string]topology.Port) error {
	if wire.TargetNodeID == "" {
		return fmt.Errorf("overlay: wire %s has no target node", wire.ID)
	}
	if _, ok := nodes[wire.TargetNodeID]; !ok {
		return fmt.Errorf("overlay: wire %s target node %s not found", wire.ID, wire.TargetNodeID)
	}
	target, ok := ports[wire.TargetPortID]
	if !ok {
		return fmt.Errorf("overlay: wire %s target port %s not found", wire.ID, wire.TargetPortID)
	}
	switch target.Kind {
	case topology.PortDirectExit:
		return nil
	case topology.PortLocalService:
		if strings.TrimSpace(target.TargetAddr) == "" {
			return fmt.Errorf("overlay: wire %s target has no address", wire.ID)
		}
		return nil
	default:
		return fmt.Errorf("overlay: wire %s has invalid proxy target kind %s", wire.ID, target.Kind)
	}
}

func parseProtocols(raw string) ([]string, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return []string{"tcp"}, nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part != "tcp" && part != "udp" {
			return nil, fmt.Errorf("unsupported protocol %q", part)
		}
		if _, ok := seen[part]; ok {
			continue
		}
		seen[part] = struct{}{}
		out = append(out, part)
	}
	if len(out) == 0 {
		return []string{"tcp"}, nil
	}
	return out, nil
}

func (e *Engine) startListener(spec listenerSpec) (*wireListener, error) {
	listener := &wireListener{
		e:     e,
		spec:  spec,
		stop:  make(chan struct{}),
		flows: make(map[string]*udpFlow),
	}
	switch spec.mode {
	case "proxy", "tcp":
		ln, err := net.Listen("tcp", spec.addr)
		if err != nil {
			return nil, fmt.Errorf("overlay: listen %s: %w", spec.addr, err)
		}
		listener.ln = ln
	case "udp":
		pc, err := net.ListenPacket("udp", spec.addr)
		if err != nil {
			return nil, fmt.Errorf("overlay: listen %s/udp: %w", spec.addr, err)
		}
		listener.pc = pc
	default:
		return nil, fmt.Errorf("overlay: unsupported listener mode %q", spec.mode)
	}

	var started bool
	if spec.mode == "udp" {
		started = e.spawn(func() { e.serveUDP(listener) })
	} else {
		started = e.spawn(func() { e.serveTCP(listener) })
	}
	if !started {
		_ = listener.close()
		return nil, errors.New("overlay: engine is closed")
	}
	return listener, nil
}

func (l *wireListener) close() error {
	var err error
	l.once.Do(func() {
		close(l.stop)
		if l.ln != nil {
			err = l.ln.Close()
		}
		if l.pc != nil {
			if closeErr := l.pc.Close(); err == nil {
				err = closeErr
			}
		}
		l.flowsMu.Lock()
		flows := make([]*udpFlow, 0, len(l.flows))
		for _, flow := range l.flows {
			flows = append(flows, flow)
		}
		l.flows = make(map[string]*udpFlow)
		l.flowsMu.Unlock()
		for _, flow := range flows {
			flow.stop()
		}
	})
	return err
}

func (e *Engine) serveTCP(listener *wireListener) {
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
			if listener.spec.mode == "proxy" {
				e.handleProxyConn(client, listener.spec.sourcePortID)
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
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	target, err := e.dialNode(ctx, spec.targetNodeID, spec.via, "tcp", spec.targetAddr, spec.wireID)
	if err != nil {
		return
	}
	if !e.trackConn(target) {
		_ = target.Close()
		return
	}
	defer e.untrackConn(target)
	defer target.Close()
	e.relayCounted(client, target, spec.wireID)
}

func (e *Engine) serveUDP(listener *wireListener) {
	buf := make([]byte, udpFrameMaxBytes)
	for {
		n, addr, err := listener.pc.ReadFrom(buf)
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
		payload := append([]byte(nil), buf[:n]...)
		key := addr.String()

		listener.flowsMu.Lock()
		flow := listener.flows[key]
		if flow == nil {
			flow = newUDPFlow(e, listener, listener.spec, addr, key)
			listener.flows[key] = flow
			if !e.spawn(flow.run) {
				flow.stop()
			}
		}
		listener.flowsMu.Unlock()
		flow.push(payload)
	}
}

func (e *Engine) removeUDPFlow(listener *wireListener, key string, flow *udpFlow) {
	listener.flowsMu.Lock()
	if listener.flows[key] == flow {
		delete(listener.flows, key)
	}
	listener.flowsMu.Unlock()
}

func (e *Engine) relayCounted(client, target net.Conn, wireID string) {
	counter := e.counterFor(wireID)
	pipeBoth(client, target, &counter.up, &counter.down)
}

func (e *Engine) counterFor(wireID string) *wireCounter {
	e.statsMu.Lock()
	defer e.statsMu.Unlock()
	counter := e.stats[wireID]
	if counter == nil {
		counter = newWireCounter()
		e.stats[wireID] = counter
	}
	return counter
}

func (e *Engine) syncStats(wires []topology.Wire) {
	desired := make(map[string]struct{})
	for _, wire := range wires {
		if wire.Enabled && wire.SourceNodeID == e.selfNodeID() {
			desired[wire.ID] = struct{}{}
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
			e.stats[id] = newWireCounter()
		}
	}
	e.statsMu.Unlock()
}

func newWireCounter() *wireCounter {
	return &wireCounter{lastAt: time.Now()}
}

func (e *Engine) closeAllListeners() {
	e.listenerMu.Lock()
	listeners := make([]*wireListener, 0, len(e.listeners))
	for _, listener := range e.listeners {
		listeners = append(listeners, listener)
	}
	e.listeners = make(map[string]*wireListener)
	e.listenerMu.Unlock()
	for _, listener := range listeners {
		_ = listener.close()
	}
}

type udpFlow struct {
	e      *Engine
	listen *wireListener
	spec   listenerSpec
	client net.Addr
	key    string
	queue  chan []byte
	done   chan struct{}
	once   sync.Once
	connMu sync.Mutex
	conn   net.Conn
	last   atomic.Int64
}

func newUDPFlow(e *Engine, listener *wireListener, spec listenerSpec, client net.Addr, key string) *udpFlow {
	flow := &udpFlow{
		e:      e,
		listen: listener,
		spec:   spec,
		client: client,
		key:    key,
		queue:  make(chan []byte, 64),
		done:   make(chan struct{}),
	}
	flow.touch()
	return flow
}

func (f *udpFlow) push(payload []byte) {
	f.touch()
	select {
	case <-f.done:
	case f.queue <- payload:
	default:
	}
}

func (f *udpFlow) touch() {
	f.last.Store(time.Now().UnixNano())
}

func (f *udpFlow) setConn(conn net.Conn) bool {
	f.connMu.Lock()
	defer f.connMu.Unlock()
	select {
	case <-f.done:
		_ = conn.Close()
		return false
	default:
		f.conn = conn
		return true
	}
}

func (f *udpFlow) stop() {
	f.once.Do(func() {
		close(f.done)
		f.connMu.Lock()
		if f.conn != nil {
			_ = f.conn.Close()
		}
		f.connMu.Unlock()
	})
}

func (f *udpFlow) run() {
	defer f.e.removeUDPFlow(f.listen, f.key, f)
	defer f.stop()
	ctx, cancel := context.WithTimeout(f.e.ctx, 15*time.Second)
	defer cancel()
	conn, err := f.e.dialNode(ctx, f.spec.targetNodeID, f.spec.via, "udp", f.spec.targetAddr, f.spec.wireID)
	if err != nil {
		return
	}
	if !f.e.trackConn(conn) || !f.setConn(conn) {
		_ = conn.Close()
		return
	}
	defer f.e.untrackConn(conn)
	defer conn.Close()

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		buf := make([]byte, udpFrameMaxBytes)
		for {
			n, err := conn.Read(buf)
			if err == nil {
				if _, err := f.listen.pc.WriteTo(buf[:n], f.client); err != nil {
					return
				}
				f.e.counterFor(f.spec.wireID).down.Add(int64(n))
				f.touch()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer ioWG.Done()
		for {
			select {
			case <-f.done:
				return
			case payload := <-f.queue:
				n, err := conn.Write(payload)
				if n > 0 {
					f.e.counterFor(f.spec.wireID).up.Add(int64(n))
					f.touch()
				}
				if err != nil {
					return
				}
			}
		}
	}()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-f.done:
			_ = conn.Close()
			ioWG.Wait()
			return
		case <-ticker.C:
			last := time.Unix(0, f.last.Load())
			if time.Since(last) > udpIdleTimeout {
				_ = conn.Close()
				ioWG.Wait()
				return
			}
		}
	}
}

func (e *Engine) proxyWires(sourcePortID string) []topology.Wire {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	var out []topology.Wire
	for _, wire := range e.wires {
		if wire.Enabled && wire.SourceNodeID == e.selfNodeID() && wire.SourcePortID == sourcePortID {
			out = append(out, wire)
		}
	}
	sortWires(out)
	return out
}

func (e *Engine) wireTarget(wire topology.Wire) (topology.Port, bool) {
	port, ok := e.port(wire.TargetPortID)
	if !ok {
		return topology.Port{}, false
	}
	return port, true
}
