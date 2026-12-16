package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"
	"time"

	yamux "github.com/libp2p/go-yamux/v5"
	"github.com/sagernet/sing/common/control"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

const tcpALPN = "portrait-tcp/1"

const tcpFlowALPN = "portrait-tcp/2"
const tcpAuxALPN = "portrait-aux/1"

func (link *tcpLink) muxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	// Yamux queues up to 64 frames. Bound the bytes a bulk transfer can
	// queue ahead of an interactive stream on a non-local path.
	if link.handshake >= 5*time.Millisecond {
		cfg.MaxMessageSize = 1408
	}
	cfg.EnableKeepAlive = false // The mesh control stream measures liveness on both carriers.
	cfg.MaxIncomingStreams = 1024
	// Keep at least two logical windows of credit so a window update
	// can cross a high-RTT path while the next batch is in flight.
	cfg.InitialStreamWindowSize = 2 * flowWindow
	cfg.MaxStreamWindowSize = 16 << 20
	cfg.ReadBufSize = 32 << 10
	return cfg
}

func (s *Service) acceptTCPLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	slots := make(chan struct{}, 64)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-slots }()
			link, err := s.handshakeTCP(ctx, conn, "", false, false)
			if err != nil {
				_ = conn.Close()
				return
			}
			if link.conn.ConnectionState().NegotiatedProtocol == tcpAuxALPN {
				s.acceptAux(link)
				return
			}
			mux, err := yamux.Server(link.conn, link.muxConfig(), nil)
			if err != nil {
				_ = conn.Close()
				return
			}
			s.startSession(link.session(false, mux))
		}()
	}
}

type tcpStats struct {
	sent, retrans, bytes uint64
	rtt                  time.Duration
}

type tcpLink struct {
	handshake time.Duration
	conn      *tls.Conn
	key       sessionKey
}

func (link *tcpLink) session(outbound bool, mux *yamux.Session) *peerSession {
	p := newPeerSession(link.key, outbound, mux)
	p.tcp, _ = link.conn.NetConn().(*net.TCPConn)
	p.supportsFlow = link.conn.ConnectionState().NegotiatedProtocol == tcpFlowALPN
	p.auxSlots = make(chan struct{}, maxAux)
	return p
}

// A seed only knows the common mesh DNS name. All subsequent dials also
// verify the exact requested identity before any stream can be registered.
func (s *Service) handshakeTCP(ctx context.Context, raw net.Conn, expected string, outbound, aux bool) (*tcpLink, error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if tcp, ok := raw.(*net.TCPConn); ok {
		tuneTCP(tcp)
	}
	cfg := s.serverTLS.Clone()
	wrap := tls.Server

	if outbound {
		cfg = s.clientTLS.Clone()
		if expected != "" {
			cfg.ServerName = pcrypto.NodeMeshDNS(expected)
		}
		wrap = tls.Client
	}
	cfg.NextProtos = []string{tcpFlowALPN, tcpALPN}
	if !outbound {
		cfg.NextProtos = append(cfg.NextProtos, tcpAuxALPN)
	} else if aux {
		cfg.NextProtos = []string{tcpAuxALPN}
	}
	conn := wrap(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	state := conn.ConnectionState()
	id, _, err := pcrypto.PeerNodeIDFromTLS(state)
	if err != nil || id == "" || id == s.opts.Identity.NodeID || (expected != "" && id != expected) || state.NegotiatedProtocol == "" {
		return nil, errors.New("transport: invalid TCP mesh peer")
	}
	// Only the winning candidate sends the preface. A parallel losing
	// handshake must never displace the established session on the server.
	if !outbound && state.NegotiatedProtocol != tcpAuxALPN {
		stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
		var preface [1]byte
		_, err = io.ReadFull(conn, preface[:])
		if !stop() || err != nil || preface[0] != streamKindControl {
			return nil, errors.New("transport: TCP candidate cancelled")
		}
	}
	return &tcpLink{conn: conn, key: sessionKey{id, topology.MeshTCP}, handshake: time.Since(start)}, nil
}

func (s *Service) tcpDialer() *net.Dialer {
	dialer := &net.Dialer{Timeout: 1500 * time.Millisecond}
	local := s.udpConn.LocalAddr().(*net.UDPAddr)
	if !local.IP.IsUnspecified() {
		dialer.LocalAddr = &net.TCPAddr{IP: local.IP, Zone: local.Zone}
	}
	s.netMu.RLock()
	index, name := s.uplinkIndex, s.natInfo.Uplink
	s.netMu.RUnlock()
	var bind control.Func
	if index != 0 {
		_, finder := s.defaultInterface()
		bind = control.BindToInterface(finder, name, index)
	}
	dialer.Control = func(network, addr string, raw syscall.RawConn) error {
		target, err := net.ResolveTCPAddr(network, addr)
		if err != nil || target.IP.IsUnspecified() || s.magic.ignoredSource(target.IP) {
			return errors.New("transport: excluded TCP mesh address")
		}
		if bind != nil {
			return bind(network, addr, raw)
		}
		return nil
	}
	return dialer
}

// Race a bounded number of addresses. Only the winner starts a mux so a
// slower LAN or stale public candidate cannot replace an active session.
func (s *Service) dialTCP(ctx context.Context, expected string, addrs []string) (string, error) {
	if len(addrs) == 0 {
		return "", errors.New("transport: no TCP mesh addresses")
	}
	ctx, cancel := context.WithCancel(ctx)
	dialer := s.tcpDialer()
	type result struct {
		link *tcpLink
		err  error
	}
	results := make(chan result)
	jobs := make(chan string, len(addrs))
	for _, addr := range addrs {
		jobs <- addr
	}
	close(jobs)
	var workers sync.WaitGroup
	for i := range min(len(addrs), 3) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if i > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(i) * 75 * time.Millisecond):
				}
			}
			for addr := range jobs {
				if ctx.Err() != nil {
					return
				}
				raw, err := dialer.DialContext(ctx, "tcp", addr)
				var link *tcpLink
				if err == nil {
					link, err = s.handshakeTCP(ctx, raw, expected, true, false)
					if err != nil {
						_ = raw.Close()
					}
				}
				select {
				case results <- result{link, err}:
				case <-ctx.Done():
					if link != nil {
						_ = link.conn.Close()
					}
					return
				}
				if link != nil {
					return
				}
			}
		}()
	}
	defer workers.Wait()
	defer cancel()
	var lastErr error
	for range addrs {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case r := <-results:
			if r.err != nil {
				lastErr = r.err
				continue
			}
			link := r.link
			if s.sessionFor(link.key) != nil {
				_ = link.conn.Close()
				return link.key.nodeID, nil
			}
			deadline, _ := ctx.Deadline()
			_ = link.conn.SetWriteDeadline(deadline)
			if _, err := link.conn.Write([]byte{streamKindControl}); err != nil {
				_ = link.conn.Close()
				return "", err
			}
			_ = link.conn.SetWriteDeadline(time.Time{})
			mux, err := yamux.Client(link.conn, link.muxConfig(), nil)
			if err != nil {
				_ = link.conn.Close()
				return "", err
			}
			return link.key.nodeID, s.startOutbound(ctx, link.session(true, mux))
		}
	}
	return "", lastErr
}

// ListenMesh reserves the same port on both protocols. With :0 the kernel
// may choose a UDP port already in use by a TCP-only listener.
func ListenMesh(addr *net.UDPAddr) (*net.UDPConn, net.Listener, error) {
	for attempt := 0; ; attempt++ {
		udp, err := net.ListenUDP("udp", addr)
		if err != nil {
			return nil, nil, fmt.Errorf("transport: listen UDP %s: %w", addr, err)
		}
		bound := udp.LocalAddr().(*net.UDPAddr)
		tcp, err := net.ListenTCP("tcp", &net.TCPAddr{IP: bound.IP, Port: bound.Port, Zone: bound.Zone})
		if err == nil {
			return udp, tcp, nil
		}
		_ = udp.Close()
		if addr.Port != 0 || attempt >= 15 || !errors.Is(err, syscall.EADDRINUSE) {
			return nil, nil, fmt.Errorf("transport: listen TCP %s: %w", bound, err)
		}
	}
}
