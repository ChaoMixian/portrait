package meshtun

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing-tun/gtcpip/header"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"portrait/internal/tunhelper"
)

func TestAddrForNode(t *testing.T) {
	prefixMasked := Prefix.Masked().Addr().As4()
	base := binary.BigEndian.Uint32(prefixMasked[:])
	hostMask := uint32(1<<(32-Prefix.Bits())) - 1
	seen := make(map[netip.Addr]string)
	for _, nodeID := range []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", ""} {
		addr := AddrForNode(nodeID)
		if again := AddrForNode(nodeID); again != addr {
			t.Fatalf("AddrForNode(%q) is not deterministic: %s != %s", nodeID, addr, again)
		}
		if !addr.Is4() {
			t.Fatalf("AddrForNode(%q) = %s, want IPv4", nodeID, addr)
		}
		if !Prefix.Contains(addr) {
			t.Fatalf("AddrForNode(%q) = %s, outside %s", nodeID, addr, Prefix)
		}
		raw := addr.As4()
		host := binary.BigEndian.Uint32(raw[:]) & hostMask
		if host == 0 || host == hostMask {
			t.Fatalf("AddrForNode(%q) = %s, reserved host %#x", nodeID, addr, host)
		}
		if binary.BigEndian.Uint32(raw[:])&^hostMask != base {
			t.Fatalf("AddrForNode(%q) = %s, changed network bits", nodeID, addr)
		}
		if previous, loaded := seen[addr]; loaded {
			t.Fatalf("AddrForNode(%q) collides with %q at %s", nodeID, previous, addr)
		}
		seen[addr] = nodeID
	}
}

func TestStreamTUNMarksDeadOnReadError(t *testing.T) {
	writer, reader := net.Pipe()
	health := &tunHealth{}
	stream := newStreamTUN("probe", tunhelper.NewPacketStream(writer), health)

	_ = reader.Close()
	if _, err := stream.Read(make([]byte, 64)); err == nil {
		t.Fatal("Read after peer close unexpectedly succeeded")
	}
	if !health.dead.Load() {
		t.Fatal("stream error did not mark TUN unhealthy")
	}
	_ = stream.Close()
}

func TestStreamTUNCloseDoesNotMarkDead(t *testing.T) {
	writer, reader := net.Pipe()
	defer reader.Close()
	health := &tunHealth{}
	stream := newStreamTUN("probe", tunhelper.NewPacketStream(writer), health)

	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if health.dead.Load() {
		t.Fatal("intentional close marked TUN unhealthy")
	}
}

func TestHandlerTCPLocal(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go serveEcho(t, listener)

	self := netip.MustParseAddr("100.64.0.5")
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	dialer := &recordingDialer{
		dial: func(ctx context.Context, nodeID, network, address string) (net.Conn, error) {
			return nil, errors.New("unexpected mesh dial")
		},
	}
	handler := NewHandler(self, dialer, nil)
	tunSide, appSide := net.Pipe()
	defer appSide.Close()
	closeCh := make(chan error, 1)
	go handler.NewConnectionEx(
		context.Background(),
		tunSide,
		M.SocksaddrFrom(netip.MustParseAddr("100.64.0.2"), 34567),
		M.SocksaddrFrom(self, port),
		func(err error) { closeCh <- err },
	)

	payload := []byte("hello from the mesh")
	if _, err = appSide.Write(payload); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len(payload))
	if _, err = io.ReadFull(appSide, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != string(payload) {
		t.Fatalf("echo = %q, want %q", response, payload)
	}
	if calls := dialer.Calls(); len(calls) != 0 {
		t.Fatalf("self address used DialNode: %+v", calls)
	}
	_ = appSide.Close()
	if err = waitForClose(t, closeCh); err != nil {
		t.Fatalf("TCP close error: %v", err)
	}
}

func TestHandlerTCPRemote(t *testing.T) {
	self := netip.MustParseAddr("100.64.0.5")
	remoteAddr := AddrForNode("remote-node")
	const remotePort = 4242
	dialer := &recordingDialer{
		dial: func(ctx context.Context, nodeID, network, address string) (net.Conn, error) {
			client, server := net.Pipe()
			go echoPipe(server)
			return client, nil
		},
	}
	resolver := func(addr netip.Addr) (string, bool) {
		if addr == remoteAddr {
			return "remote-node", true
		}
		return "", false
	}
	handler := NewHandler(self, dialer, resolver)
	tunSide, appSide := net.Pipe()
	defer appSide.Close()
	closeCh := make(chan error, 1)
	go handler.NewConnectionEx(
		context.Background(),
		tunSide,
		M.SocksaddrFrom(netip.MustParseAddr("100.64.0.2"), 34567),
		M.SocksaddrFrom(remoteAddr, remotePort),
		func(err error) { closeCh <- err },
	)

	payload := []byte("hello remote")
	if _, err := appSide.Write(payload); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len(payload))
	if _, err := io.ReadFull(appSide, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != string(payload) {
		t.Fatalf("echo = %q, want %q", response, payload)
	}
	calls := dialer.Calls()
	if len(calls) != 1 {
		t.Fatalf("DialNode calls = %d, want 1", len(calls))
	}
	if calls[0].nodeID != "remote-node" {
		t.Fatalf("nodeID = %q, want remote-node", calls[0].nodeID)
	}
	if calls[0].network != "tcp" {
		t.Fatalf("network = %q, want tcp", calls[0].network)
	}
	if calls[0].address != "127.0.0.1:4242" {
		t.Fatalf("address = %q, want 127.0.0.1:4242", calls[0].address)
	}
	if len(calls[0].via) != 0 {
		t.Fatalf("via = %v, want empty", calls[0].via)
	}
	_ = appSide.Close()
	if err := waitForClose(t, closeCh); err != nil {
		t.Fatalf("TCP close error: %v", err)
	}
}

func TestHandlerTCPUnknownAddress(t *testing.T) {
	self := netip.MustParseAddr("100.64.0.5")
	unknownAddr := AddrForNode("unknown-node")
	dialer := &recordingDialer{}
	resolver := func(addr netip.Addr) (string, bool) {
		return "", false
	}
	handler := NewHandler(self, dialer, resolver)
	tunSide, appSide := net.Pipe()
	defer appSide.Close()
	closeCh := make(chan error, 1)
	handler.NewConnectionEx(
		context.Background(),
		tunSide,
		M.SocksaddrFrom(netip.MustParseAddr("100.64.0.2"), 34567),
		M.SocksaddrFrom(unknownAddr, 80),
		func(err error) { closeCh <- err },
	)
	if err := waitForClose(t, closeCh); err == nil {
		t.Fatal("unknown address closed without an error")
	}
	if calls := dialer.Calls(); len(calls) != 0 {
		t.Fatalf("unknown address used DialNode: %+v", calls)
	}
}

func TestHandlerUDPRemote(t *testing.T) {
	echoServer, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoServer.Close()
	go serveUDPEcho(echoServer)

	self := netip.MustParseAddr("100.64.0.5")
	remoteAddr := AddrForNode("udp-node")
	port := uint16(echoServer.LocalAddr().(*net.UDPAddr).Port)
	dialer := &recordingDialer{
		dial: func(ctx context.Context, nodeID, network, address string) (net.Conn, error) {
			var netDialer net.Dialer
			return netDialer.DialContext(ctx, network, address)
		},
	}
	resolver := func(addr netip.Addr) (string, bool) {
		if addr == remoteAddr {
			return "udp-node", true
		}
		return "", false
	}
	handler := NewHandler(self, dialer, resolver)
	handler.udpTimeout = 2 * time.Second
	tunConn := newFakePacketConn()
	closeCh := make(chan error, 1)
	go handler.NewPacketConnectionEx(
		context.Background(),
		tunConn,
		M.SocksaddrFrom(netip.MustParseAddr("100.64.0.2"), 34567),
		M.SocksaddrFrom(remoteAddr, port),
		func(err error) { closeCh <- err },
	)

	tunConn.readCh <- []byte("ping")
	select {
	case written := <-tunConn.writeCh:
		if string(written.data) != "echo:ping" {
			t.Fatalf("UDP response = %q, want echo:ping", written.data)
		}
		wantDestination := M.SocksaddrFrom(remoteAddr, port)
		if written.destination != wantDestination {
			t.Fatalf("UDP destination = %s, want %s", written.destination, wantDestination)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for UDP response")
	}
	calls := dialer.Calls()
	if len(calls) != 1 {
		t.Fatalf("DialNode calls = %d, want 1", len(calls))
	}
	if calls[0].nodeID != "udp-node" || calls[0].network != "udp" {
		t.Fatalf("unexpected UDP dial: %+v", calls[0])
	}
	if calls[0].address != localAddress(port) {
		t.Fatalf("UDP address = %q, want %q", calls[0].address, localAddress(port))
	}
	_ = tunConn.Close()
	if err = waitForClose(t, closeCh); err != nil {
		t.Fatalf("UDP close error: %v", err)
	}
}

func TestHandlerUDPIdleTimeout(t *testing.T) {
	echoServer, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoServer.Close()
	remoteAddr := AddrForNode("idle-node")
	port := uint16(echoServer.LocalAddr().(*net.UDPAddr).Port)
	dialer := &recordingDialer{
		dial: func(ctx context.Context, nodeID, network, address string) (net.Conn, error) {
			var netDialer net.Dialer
			return netDialer.DialContext(ctx, network, address)
		},
	}
	handler := NewHandler(netip.MustParseAddr("100.64.0.5"), dialer, func(addr netip.Addr) (string, bool) {
		if addr == remoteAddr {
			return "idle-node", true
		}
		return "", false
	})
	handler.udpTimeout = 100 * time.Millisecond
	tunConn := newFakePacketConn()
	closeCh := make(chan error, 1)
	go handler.NewPacketConnectionEx(
		context.Background(),
		tunConn,
		M.SocksaddrFrom(netip.MustParseAddr("100.64.0.2"), 34567),
		M.SocksaddrFrom(remoteAddr, port),
		func(err error) { closeCh <- err },
	)
	if err = waitForClose(t, closeCh); err != nil {
		t.Fatalf("idle UDP close error: %v", err)
	}
}

func TestJudgeFlow(t *testing.T) {
	self := netip.MustParseAddr("100.64.0.5")
	handler := NewHandler(self, nil, nil)
	source := netip.MustParseAddrPort("100.64.0.2:1234")
	inside := netip.MustParseAddrPort("100.64.1.9:80")
	outside := netip.MustParseAddrPort("10.0.0.1:80")
	if verdict := handler.JudgeFlow(6, source, inside, nil); verdict.Action != tun.ActionAccept {
		t.Fatalf("in-prefix verdict = %v, want accept", verdict.Action)
	}
	if verdict := handler.JudgeFlow(6, source, outside, nil); verdict.Action != tun.ActionReject {
		t.Fatalf("out-of-prefix verdict = %v, want reject", verdict.Action)
	}
	if verdict := handler.JudgeFlow(1, source, inside, nil); verdict.Action != tun.ActionDrop {
		t.Fatalf("remote ICMP verdict = %v, want drop", verdict.Action)
	}
}

type dialCall struct {
	nodeID  string
	via     []string
	network string
	address string
}

type recordingDialer struct {
	mu    sync.Mutex
	calls []dialCall
	dial  func(ctx context.Context, nodeID, network, address string) (net.Conn, error)
}

func (d *recordingDialer) DialNode(ctx context.Context, nodeID string, via []string, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, dialCall{
		nodeID:  nodeID,
		via:     append([]string(nil), via...),
		network: network,
		address: address,
	})
	dial := d.dial
	d.mu.Unlock()
	if dial == nil {
		return nil, errors.New("unexpected DialNode call")
	}
	return dial(ctx, nodeID, network, address)
}

func (d *recordingDialer) Calls() []dialCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]dialCall(nil), d.calls...)
}

func serveEcho(t *testing.T, listener net.Listener) {
	t.Helper()
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = io.Copy(conn, conn)
}

func echoPipe(conn net.Conn) {
	defer conn.Close()
	data := make([]byte, 4096)
	for {
		n, err := conn.Read(data)
		if n > 0 {
			if _, writeErr := conn.Write(data[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func serveUDPEcho(conn net.PacketConn) {
	data := make([]byte, 65535)
	for {
		n, addr, err := conn.ReadFrom(data)
		if err != nil {
			return
		}
		response := append([]byte("echo:"), data[:n]...)
		if _, err = conn.WriteTo(response, addr); err != nil {
			return
		}
	}
}

func waitForClose(t *testing.T, closeCh <-chan error) error {
	t.Helper()
	select {
	case err := <-closeCh:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for onClose")
		return nil
	}
}

type udpWrite struct {
	data        []byte
	destination M.Socksaddr
}

type fakePacketConn struct {
	readCh    chan []byte
	writeCh   chan udpWrite
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakePacketConn() *fakePacketConn {
	return &fakePacketConn{
		readCh:  make(chan []byte, 4),
		writeCh: make(chan udpWrite, 4),
		closed:  make(chan struct{}),
	}
}

func (c *fakePacketConn) ReadPacket(buffer *buf.Buffer) (M.Socksaddr, error) {
	select {
	case data := <-c.readCh:
		_, err := buffer.Write(data)
		return M.Socksaddr{}, err
	case <-c.closed:
		return M.Socksaddr{}, net.ErrClosed
	}
}

func (c *fakePacketConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	data := append([]byte(nil), buffer.Bytes()...)
	buffer.Release()
	select {
	case c.writeCh <- udpWrite{data: data, destination: destination}:
		return nil
	case <-c.closed:
		return net.ErrClosed
	}
}

func (c *fakePacketConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
	})
	return nil
}

func (c *fakePacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(100, 64, 0, 9), Port: 12345}
}

func (c *fakePacketConn) SetDeadline(deadline time.Time) error {
	return nil
}

func (c *fakePacketConn) SetReadDeadline(deadline time.Time) error {
	return nil
}

func (c *fakePacketConn) SetWriteDeadline(deadline time.Time) error {
	return nil
}

var _ N.PacketConn = (*fakePacketConn)(nil)

func TestAddrForNodeInPrefix(t *testing.T) {
	prefixes := []string{"100.64.0.0/10", "10.99.0.0/16", "172.30.1.0/24", "192.168.250.0/28"}
	for _, raw := range prefixes {
		prefix := netip.MustParsePrefix(raw)
		broadcast := tun.BroadcastAddr([]netip.Prefix{prefix})
		for _, id := range []string{"node-a", "node-b", "node-c", "zyr", "chromefish", "a1natas", "lovelyfish"} {
			addr := AddrForNodeInPrefix(id, prefix)
			if !prefix.Contains(addr) {
				t.Fatalf("AddrForNodeInPrefix(%q, %s) = %s, outside prefix", id, raw, addr)
			}
			if addr == prefix.Masked().Addr() || addr == broadcast {
				t.Fatalf("AddrForNodeInPrefix(%q, %s) = %s, hit reserved address", id, raw, addr)
			}
			if !tun.HasNextAddress(netip.PrefixFrom(addr, prefix.Bits()), 1) || addr.Next() == broadcast {
				t.Fatalf("AddrForNodeInPrefix(%q, %s) = %s, next address %s is unusable", id, raw, addr, addr.Next())
			}
		}
	}
}

type fakePinger struct {
	err   error
	calls chan string
}

func (p *fakePinger) PingNode(ctx context.Context, nodeID string) error {
	if p.calls != nil {
		p.calls <- nodeID
	}
	return p.err
}

type fakeReturn struct {
	headroom int
	packets  chan []byte
}

func (r *fakeReturn) ReturnHeadroom() int { return r.headroom }

func (r *fakeReturn) ReturnPackets(packets [][]byte) [][]byte {
	for _, pkt := range packets {
		copied := append([]byte(nil), pkt...)
		r.packets <- copied
	}
	return nil
}

func buildTestICMPEchoRequest(src, dst netip.Addr, ident, seq uint16, payload []byte) []byte {
	totalLen := header.IPv4MinimumSize + header.ICMPv4MinimumSize + len(payload)
	pkt := make([]byte, totalLen)
	ipHdr := header.IPv4(pkt)
	ipHdr.Encode(&header.IPv4Fields{
		TotalLength: uint16(totalLen),
		TTL:         64,
		Protocol:    uint8(header.ICMPv4ProtocolNumber),
		SrcAddr:     src,
		DstAddr:     dst,
	})
	icmpHdr := header.ICMPv4(ipHdr.Payload())
	icmpHdr.SetType(header.ICMPv4Echo)
	icmpHdr.SetCode(0)
	icmpHdr.SetIdent(ident)
	icmpHdr.SetSequence(seq)
	copy(icmpHdr.Payload(), payload)
	icmpHdr.SetChecksum(header.ICMPv4Checksum(icmpHdr, 0))
	ipHdr.SetChecksum(^ipHdr.CalculateChecksum())
	return pkt
}

func TestICMPPortEcho(t *testing.T) {
	prefix := netip.MustParsePrefix("10.99.0.0/16")
	self := AddrForNodeInPrefix("self-node", prefix)
	peer := AddrForNodeInPrefix("peer-node", prefix)

	pinger := &fakePinger{calls: make(chan string, 2)}
	ret := &fakeReturn{headroom: 12, packets: make(chan []byte, 2)}
	port := newICMPPort(context.Background(), self, defaultMTU, pinger, func(addr netip.Addr) (string, bool) {
		if addr == peer {
			return "peer-node", true
		}
		return "", false
	})
	defer port.Close()
	if err := port.AttachReturn(ret); err != nil {
		t.Fatalf("AttachReturn: %v", err)
	}

	handler := NewHandlerWithPrefix(prefix, self, nil, nil, port)
	verdict := handler.JudgeFlow(uint8(header.ICMPv4ProtocolNumber), netip.AddrPortFrom(self, 42), netip.AddrPortFrom(peer, 0), nil)
	if verdict.Action != tun.ActionFlow || verdict.Port != port {
		t.Fatalf("remote ICMPv4 verdict = %+v, want ActionFlow with icmpPort", verdict)
	}

	req := buildTestICMPEchoRequest(self, peer, 0x1234, 7, []byte("hello-mesh"))
	if err := port.WritePackets([][]byte{req}); err != nil {
		t.Fatalf("WritePackets: %v", err)
	}
	select {
	case target := <-pinger.calls:
		if target != "peer-node" {
			t.Fatalf("pinged node = %q, want peer-node", target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PingNode call")
	}
	select {
	case replyRaw := <-ret.packets:
		if len(replyRaw) != ret.headroom+len(req) {
			t.Fatalf("reply len = %d, want %d", len(replyRaw), ret.headroom+len(req))
		}
		ipHdr := header.IPv4(replyRaw[ret.headroom:])
		if ipHdr.SourceAddr() != peer || ipHdr.DestinationAddr() != self {
			t.Fatalf("reply src/dst = %s -> %s, want %s -> %s", ipHdr.SourceAddr(), ipHdr.DestinationAddr(), peer, self)
		}
		if !ipHdr.IsChecksumValid() {
			t.Fatal("reply IPv4 checksum invalid")
		}
		icmpHdr := header.ICMPv4(ipHdr.Payload())
		if icmpHdr.Type() != header.ICMPv4EchoReply || icmpHdr.Ident() != 0x1234 || icmpHdr.Sequence() != 7 {
			t.Fatalf("unexpected ICMP reply type=%d ident=%#x seq=%d", icmpHdr.Type(), icmpHdr.Ident(), icmpHdr.Sequence())
		}
		if string(icmpHdr.Payload()) != "hello-mesh" {
			t.Fatalf("reply payload = %q, want hello-mesh", string(icmpHdr.Payload()))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ICMP reply")
	}

	pinger.err = errors.New("peer offline")
	if err := port.WritePackets([][]byte{req}); err != nil {
		t.Fatalf("WritePackets offline: %v", err)
	}
	<-pinger.calls
	select {
	case unexpected := <-ret.packets:
		t.Fatalf("offline peer must not produce reply, got %d bytes", len(unexpected))
	case <-time.After(150 * time.Millisecond):
	}
}
