package overlay

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"portrait/internal/topology"
)

type fakeHub struct {
	mu    sync.Mutex
	nodes map[string]*fakeNode
}

type fakeNode struct {
	id        string
	reachable bool
	transport *fakeTransport
}

type acceptedStream struct {
	peerID string
	conn   net.Conn
}

type fakeTransport struct {
	hub  *fakeHub
	node *fakeNode

	mu     sync.Mutex
	peers  map[string]bool
	closed bool

	acceptCh chan acceptedStream
	done     chan struct{}
}

func newFakeHub(t *testing.T) *fakeHub {
	t.Helper()
	return &fakeHub{nodes: make(map[string]*fakeNode)}
}

func (h *fakeHub) addNode(t *testing.T, id string, reachable bool) *fakeNode {
	t.Helper()
	node := &fakeNode{id: id, reachable: reachable}
	node.transport = &fakeTransport{
		hub:      h,
		node:     node,
		peers:    make(map[string]bool),
		acceptCh: make(chan acceptedStream, 64),
		done:     make(chan struct{}),
	}
	h.mu.Lock()
	h.nodes[id] = node
	h.mu.Unlock()
	return node
}

func (h *fakeHub) close() {
	h.mu.Lock()
	nodes := make([]*fakeNode, 0, len(h.nodes))
	for _, node := range h.nodes {
		nodes = append(nodes, node)
	}
	h.mu.Unlock()
	for _, node := range nodes {
		node.transport.close()
	}
}

func (t *fakeTransport) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	close(t.done)
	t.peers = make(map[string]bool)
	t.mu.Unlock()
}

func (t *fakeTransport) AcceptStream() (string, net.Conn, error) {
	select {
	case <-t.done:
		return "", nil, net.ErrClosed
	case item := <-t.acceptCh:
		return item.peerID, item.conn, nil
	}
}

func (t *fakeTransport) OpenStream(ctx context.Context, peerID string) (net.Conn, error) {
	t.mu.Lock()
	closed := t.closed
	connected := t.peers[peerID]
	t.mu.Unlock()
	if closed {
		return nil, net.ErrClosed
	}
	t.hub.mu.Lock()
	target := t.hub.nodes[peerID]
	t.hub.mu.Unlock()
	if target == nil {
		return nil, fmt.Errorf("unknown peer %s", peerID)
	}
	if !connected && !target.reachable {
		return nil, fmt.Errorf("peer %s is not directly reachable", peerID)
	}
	c1, c2 := net.Pipe()
	select {
	case target.transport.acceptCh <- acceptedStream{peerID: t.node.id, conn: c2}:
		return c1, nil
	case <-target.transport.done:
		_ = c1.Close()
		_ = c2.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = c1.Close()
		_ = c2.Close()
		return nil, ctx.Err()
	}
}

func (t *fakeTransport) ConnectedPeers() []string {
	t.mu.Lock()
	out := make([]string, 0, len(t.peers))
	for id := range t.peers {
		out = append(out, id)
	}
	t.mu.Unlock()
	sort.Strings(out)
	return out
}

func (h *fakeHub) connectReachable() {
	h.mu.Lock()
	nodes := make([]*fakeNode, 0, len(h.nodes))
	for _, n := range h.nodes {
		nodes = append(nodes, n)
	}
	h.mu.Unlock()
	for _, from := range nodes {
		for _, to := range nodes {
			if from.id == to.id || !to.reachable {
				continue
			}
			from.transport.mu.Lock()
			from.transport.peers[to.id] = true
			from.transport.mu.Unlock()
			to.transport.mu.Lock()
			to.transport.peers[from.id] = true
			to.transport.mu.Unlock()
		}
	}
}

type testNode struct {
	id        string
	reachable bool
	fake      *fakeNode
	engine    *Engine
}

type testCluster struct {
	t     *testing.T
	hub   *fakeHub
	nodes map[string]*testNode
	ports map[string]topology.Port
	wires []topology.Wire
}

func newTestCluster(t *testing.T, specs map[string]bool) *testCluster {
	t.Helper()
	cluster := &testCluster{
		t:     t,
		hub:   newFakeHub(t),
		nodes: make(map[string]*testNode),
		ports: make(map[string]topology.Port),
	}
	ids := make([]string, 0, len(specs))
	for id := range specs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fake := cluster.hub.addNode(t, id, specs[id])
		node := &testNode{id: id, reachable: specs[id], fake: fake}
		node.engine = New(Options{SelfNodeID: id, Transport: fake.transport})
		cluster.nodes[id] = node
	}
	cluster.hub.connectReachable()
	t.Cleanup(func() {
		for _, node := range cluster.nodes {
			_ = node.engine.Close()
		}
		cluster.hub.close()
	})
	return cluster
}

func (c *testCluster) addPort(port topology.Port) {
	c.ports[port.ID] = port
}

func (c *testCluster) addWire(wire topology.Wire) {
	c.wires = append(c.wires, wire)
}

func (c *testCluster) snapshot(selfID string) topology.Snapshot {
	ids := make([]string, 0, len(c.nodes))
	for id := range c.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	nodes := make([]topology.Node, 0, len(ids))
	for _, id := range ids {
		node := c.nodes[id]
		nodes = append(nodes, topology.Node{
			ID:    id,
			Name:  id,
			IsNAT: !node.reachable,
		})
	}
	ports := make([]topology.Port, 0, len(c.ports))
	for _, port := range c.ports {
		ports = append(ports, port)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].ID < ports[j].ID })
	wires := append([]topology.Wire(nil), c.wires...)
	sort.Slice(wires, func(i, j int) bool { return wires[i].ID < wires[j].ID })
	return topology.Snapshot{
		Nodes:  nodes,
		Ports:  ports,
		Wires:  wires,
		SelfID: selfID,
	}
}

func (c *testCluster) applyAll() {
	c.t.Helper()
	for id, node := range c.nodes {
		if err := node.engine.Apply(c.snapshot(id)); err != nil {
			c.t.Fatalf("apply %s: %v", id, err)
		}
	}
}

func (c *testCluster) apply(id string) error {
	c.t.Helper()
	return c.nodes[id].engine.Apply(c.snapshot(id))
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve tcp address: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func freeUDPAddr(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve udp address: %v", err)
	}
	addr := pc.LocalAddr().String()
	_ = pc.Close()
	return addr
}

type tcpEcho struct {
	ln   net.Listener
	addr string
}

func newTCPEcho(t *testing.T) *tcpEcho {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	echo := &tcpEcho{ln: ln, addr: ln.Addr().String()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return echo
}

type udpEcho struct {
	pc   net.PacketConn
	addr string
}

func newUDPEcho(t *testing.T) *udpEcho {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
	}
	echo := &udpEcho{pc: pc, addr: pc.LocalAddr().String()}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], addr)
		}
	}()
	t.Cleanup(func() { _ = pc.Close() })
	return echo
}

func waitFor(t *testing.T, timeout time.Duration, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func waitForLink(t *testing.T, from, to *testNode) {
	t.Helper()
	waitFor(t, 8*time.Second, from.id+" link to "+to.id, func() bool {
		for _, id := range from.fake.transport.ConnectedPeers() {
			if id == to.id {
				return true
			}
		}
		return false
	})
}

func echoOnce(t *testing.T, conn net.Conn, payload string) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != payload {
		t.Fatalf("echo = %q, want %q", buf, payload)
	}
}

func dialEcho(t *testing.T, address, payload string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", address, err)
	}
	defer conn.Close()
	echoOnce(t, conn, payload)
}

func socksConnect(t *testing.T, proxyAddr, destination string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial socks proxy: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatalf("socks greeting: %v", err)
	}
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		t.Fatalf("socks greeting response: %v", err)
	}
	if greeting != [2]byte{0x05, 0x00} {
		t.Fatalf("socks greeting response = %v", greeting)
	}
	host, portText, err := net.SplitHostPort(destination)
	if err != nil {
		t.Fatalf("destination: %v", err)
	}
	port, _ := strconv.Atoi(portText)
	ip := net.ParseIP(host).To4()
	if ip == nil {
		t.Fatalf("socks helper expects ipv4 destination, got %s", host)
	}
	request := []byte{0x05, 0x01, 0x00, 0x01}
	request = append(request, ip...)
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(port))
	request = append(request, portBytes[:]...)
	if _, err := conn.Write(request); err != nil {
		t.Fatalf("socks connect request: %v", err)
	}
	var response [10]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		t.Fatalf("socks connect response: %v", err)
	}
	if response[1] != 0 {
		t.Fatalf("socks connect rejected: %d", response[1])
	}
	_ = conn.SetDeadline(time.Time{})
	return conn
}

func httpConnect(t *testing.T, proxyAddr, destination string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial http proxy: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", destination, destination)
	if err != nil {
		t.Fatalf("http connect request: %v", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("http connect response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("http connect status = %d", response.StatusCode)
	}
	_ = conn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: conn, reader: reader}
}

func proxyURL(t *testing.T, address string) *url.URL {
	t.Helper()
	parsed, err := url.Parse("http://" + address)
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	return parsed
}
