package transport

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

const (
	meshALPN = "portrait/1"
	flowALPN = "portrait/2"

	streamKindControl byte = 0x01
	streamKindData    byte = 0x02
	streamKindFlow    byte = 0x03
	streamKindResume  byte = 0x04

	maxControlFrameBytes = 16 << 20
	// controlWriteTimeout bounds a single control frame write so a peer that
	// stops reading drops its session instead of wedging every sender.
	controlWriteTimeout = 10 * time.Second

	ctrlDigest           = "digest"
	ctrlWant             = "want"
	ctrlEntries          = "entries"
	ctrlTelemetry        = "telemetry"
	ctrlCallMeMaybe      = "call_me_maybe"
	ctrlRelayUnavailable = "relay_unavailable"
	ctrlPing             = "ping"
	ctrlPong             = "pong"
)

type controlMessage struct {
	Type       string                  `json:"t"`
	Digest     map[string]topology.HLC `json:"d,omitempty"`
	Keys       []string                `json:"k,omitempty"`
	Entries    []topology.CRDTEntry    `json:"e,omitempty"`
	OriginID   string                  `json:"o,omitempty"`
	Seq        uint64                  `json:"s,omitempty"`
	TTL        int                     `json:"ttl,omitempty"`
	Telemetry  *topology.NodeTelemetry `json:"tel,omitempty"`
	Candidates []string                `json:"c,omitempty"`
	Timestamp  int64                   `json:"ts,omitempty"`
	TargetID   string                  `json:"target,omitempty"`
}

type inboundDataStream struct {
	peerID string
	conn   net.Conn
}

// quicStreamConn adapts *quic.Stream to net.Conn with clean write-FIN +
// CancelRead on Close so bidirectional pipes never leak or hang.
type quicStreamConn struct {
	*quic.Stream
	localAddr  net.Addr
	remoteAddr net.Addr
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.localAddr }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.remoteAddr }

func (c *quicStreamConn) CloseWrite() error { return c.Stream.Close() }

func (c *quicStreamConn) Close() error {
	err := c.Stream.Close()
	c.Stream.CancelRead(0)
	return err
}

type streamMux interface {
	Open(context.Context) (net.Conn, error)
	Accept() (net.Conn, error)
	RemoteAddr() net.Addr
	CloseChan() <-chan struct{}
	Close() error
}

type quicMux struct{ *quic.Conn }

func (q quicMux) wrap(stream *quic.Stream, err error) (net.Conn, error) {
	if err != nil {
		return nil, err
	}
	return &quicStreamConn{Stream: stream, localAddr: q.LocalAddr(), remoteAddr: q.RemoteAddr()}, nil
}

func (q quicMux) Open(ctx context.Context) (net.Conn, error) { return q.wrap(q.OpenStreamSync(ctx)) }
func (q quicMux) Accept() (net.Conn, error)                  { return q.wrap(q.AcceptStream(q.Context())) }
func (q quicMux) CloseChan() <-chan struct{}                 { return q.Context().Done() }
func (q quicMux) Close() error                               { return q.CloseWithError(0, "session closed") }

type sessionKey struct {
	nodeID   string
	protocol topology.MeshTransport
}

type peerSession struct {
	sessionKey
	outbound     bool
	since        time.Time
	conn         streamMux
	tcp          *net.TCPConn
	supportsFlow bool
	auxSlots     chan struct{}
	pacer        bulkPacer
	pathQuality

	ctrl      net.Conn
	ctrlReady chan struct{}
	ctrlOnce  sync.Once
	writeMu   sync.Mutex

	closeOnce sync.Once
	done      chan struct{}
}

func newPeerSession(key sessionKey, outbound bool, conn streamMux) *peerSession {
	p := &peerSession{
		sessionKey: key,
		outbound:   outbound,
		since:      time.Now(),
		conn:       conn,
		ctrlReady:  make(chan struct{}),
		done:       make(chan struct{}),
	}
	if q, ok := conn.(quicMux); ok {
		p.supportsFlow = q.ConnectionState().TLS.NegotiatedProtocol == flowALPN
	}
	p.lastPong.Store(p.since.UnixNano())
	return p
}

func (p *peerSession) setControl(stream net.Conn) bool {
	assigned := false
	p.ctrlOnce.Do(func() {
		if q, ok := stream.(*quicStreamConn); ok {
			q.SetPriority(0, true)
		}
		p.ctrl = stream
		close(p.ctrlReady)
		assigned = true
	})
	return assigned
}

func (p *peerSession) isClosed() bool {
	if p == nil || p.conn == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	case <-p.conn.CloseChan():
		return true
	default:
		return false
	}
}

func (p *peerSession) close() {
	p.closeOnce.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
}

func (p *peerSession) send(msg controlMessage) error {
	frame, err := encodeControl(msg)
	if err != nil {
		return err
	}
	return p.sendFrame(frame)
}

func (p *peerSession) sendFrame(frame []byte) error {
	select {
	case <-p.ctrlReady:
	case <-p.done:
		return net.ErrClosed
	case <-p.conn.CloseChan():
		return net.ErrClosed
	case <-time.After(3 * time.Second):
		return errors.New("transport: control stream not ready")
	}

	// Closing ctrlReady publishes the immutable control stream to all senders.
	ctrl := p.ctrl

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.isClosed() {
		return net.ErrClosed
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
	if _, err := ctrl.Write(frame); err != nil {
		go p.close()
		return err
	}
	return nil
}

func (s *Service) openDataStream(ctx context.Context, p *peerSession, pinned bool) (net.Conn, error) {
	if p.isClosed() {
		return nil, net.ErrClosed
	}
	if p.supportsFlow && (!pinned || p.protocol == topology.MeshTCP) {
		return s.openFlow(ctx, p, pinned)
	}
	stream, err := p.openStream(ctx, streamKindData)
	if err != nil {
		return nil, err
	}
	return p.dataStream(stream), nil
}

func (p *peerSession) dataStream(stream net.Conn) net.Conn {
	return &pacedStream{Conn: stream, done: p.done, pacer: &p.pacer}
}

func (p *peerSession) openStream(ctx context.Context, kind byte) (net.Conn, error) {
	return p.openPrefixedStream(ctx, []byte{kind})
}

func (p *peerSession) openPrefixedStream(ctx context.Context, prefix []byte) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wrapped, err := p.conn.Open(ctx)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = wrapped.SetWriteDeadline(deadline)
		defer wrapped.SetWriteDeadline(time.Time{})
	}
	if _, err := wrapped.Write(prefix); err != nil {
		_ = wrapped.Close()
		return nil, err
	}
	return wrapped, nil
}

// Marshal once per broadcast. All concurrent writers share the immutable
// length-prefixed payload and retain their own control stream deadline.
func encodeControl(msg controlMessage) ([]byte, error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxControlFrameBytes {
		return nil, errors.New("transport: control frame too large")
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame, uint32(len(payload)))
	copy(frame[4:], payload)
	return frame, nil
}

func readControlMessage(r io.Reader, out *controlMessage) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if size == 0 || size > maxControlFrameBytes {
		return errors.New("transport: invalid control frame size")
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, out)
}

func defaultQUICConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:           6 * time.Second,
		MaxIdleTimeout:                 25 * time.Second,
		KeepAlivePeriod:                5 * time.Second,
		MaxIncomingStreams:             1024,
		InitialStreamReceiveWindow:     2 << 20,
		MaxStreamReceiveWindow:         16 << 20,
		InitialConnectionReceiveWindow: 4 << 20,
		MaxConnectionReceiveWindow:     32 << 20,
		InitialPacketSize:              1200,
		DisablePathMTUDiscovery:        true,
	}
}

func (s *Service) acceptQUICLoop(ctx context.Context, ln *quic.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c *quic.Conn) {
			defer s.wg.Done()
			s.handleInboundQUIC(c)
		}(conn)
	}
}

func (s *Service) handleInboundQUIC(conn *quic.Conn) {
	peerID, _, err := pcrypto.PeerNodeIDFromTLS(conn.ConnectionState().TLS)
	if err != nil || peerID == "" || peerID == s.opts.Identity.NodeID {
		_ = conn.CloseWithError(1, "invalid peer identity")
		return
	}
	s.startSession(newPeerSession(sessionKey{peerID, topology.MeshUDP}, false, quicMux{conn}))
}

func (s *Service) dialPeerQUIC(ctx context.Context, peerID string) error {
	tlsCfg := s.clientTLS.Clone()
	tlsCfg.ServerName = pcrypto.NodeMeshDNS(peerID)
	conn, err := s.quicTransport.Dial(ctx, peerAddr{nodeID: peerID}, tlsCfg, defaultQUICConfig())
	if err != nil {
		return err
	}
	gotID, _, err := pcrypto.PeerNodeIDFromTLS(conn.ConnectionState().TLS)
	if err != nil || gotID != peerID {
		_ = conn.CloseWithError(1, "peer identity mismatch")
		return errors.New("transport: peer identity mismatch")
	}

	return s.startOutbound(ctx, newPeerSession(sessionKey{peerID, topology.MeshUDP}, true, quicMux{conn}))
}

func (s *Service) startOutbound(ctx context.Context, sess *peerSession) error {
	ctrl, err := sess.openStream(ctx, streamKindControl)
	if err != nil {
		sess.close()
		return err
	}
	sess.setControl(ctrl)
	s.startSession(sess)
	if s.closed.Load() {
		return net.ErrClosed
	}
	return nil
}

func (s *Service) isPreferredDirection(peerID string, outbound bool) bool {
	if s.opts.Identity.NodeID < peerID {
		return outbound
	}
	return !outbound
}

func (s *Service) startSession(sess *peerSession) {
	var replaced *peerSession
	s.mu.Lock()
	if s.closed.Load() || sess.isClosed() {
		s.mu.Unlock()
		sess.close()
		return
	}
	if existing := s.peers[sess.sessionKey]; existing != nil && !existing.isClosed() {
		keepNew := false
		if !existing.healthy() {
			keepNew = true
		} else if sess.outbound == existing.outbound {
			// Inbound re-dial replaces stale peer session (e.g. peer restarted);
			// keep existing live outbound session to avoid redundant churn.
			keepNew = !sess.outbound
		} else {
			// Simultaneous dial glare: deterministic tie-break on NodeID.
			keepNew = s.isPreferredDirection(sess.nodeID, sess.outbound)
		}
		if !keepNew {
			s.mu.Unlock()
			sess.close()
			return
		}
		replaced = existing
	}
	s.peers[sess.sessionKey] = sess
	s.wg.Add(1)
	s.mu.Unlock()

	if replaced != nil {
		replaced.close()
	}
	go s.serveSession(sess)
	s.notifyStatus()
}

func (s *Service) serveSession(sess *peerSession) {
	defer s.wg.Done()
	peerID := sess.nodeID

	// Outbound already opened its control stream; start reading control messages
	// on it while accepting peer-initiated data streams in parallel.
	var subWG sync.WaitGroup
	if sess.outbound {
		subWG.Add(1)
		go func() {
			defer subWG.Done()
			s.readControlLoop(sess, sess.ctrl)
		}()
	}

	// Kick off anti-entropy digest, telemetry, and direct candidate exchange.
	subWG.Add(1)
	go func() {
		defer subWG.Done()
		_ = sess.send(controlMessage{
			Type:   ctrlDigest,
			Digest: s.opts.CRDT.Digest(),
		})
		_ = sess.send(s.localTelemetryMessage())
		_ = sess.send(controlMessage{Type: ctrlPing, Timestamp: time.Now().UnixNano()})
		s.sendCallMeMaybe(peerID)
	}()

	s.acceptStreamsLoop(sess, &subWG)

	sess.close()
	subWG.Wait()

	removed := false
	s.mu.Lock()
	if cur, ok := s.peers[sess.sessionKey]; ok && cur == sess {
		delete(s.peers, sess.sessionKey)
		removed = true
	}
	s.mu.Unlock()
	if removed {
		if sess.protocol == topology.MeshUDP {
			s.magic.forgetRelay(peerID)
		}
		s.notifyStatus()
		if !s.closed.Load() {
			s.triggerDial()
		}
	}
}

func (s *Service) acceptStreamsLoop(sess *peerSession, subWG *sync.WaitGroup) {
	for {
		wrapped, err := sess.conn.Accept()
		if err != nil {
			return
		}
		subWG.Add(1)
		go func(conn net.Conn) {
			defer subWG.Done()
			_ = conn.SetReadDeadline(time.Now().Add(6 * time.Second))
			var kind [1]byte
			if _, err := io.ReadFull(conn, kind[:]); err != nil {
				_ = conn.Close()
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
			switch kind[0] {
			case streamKindControl:
				if !sess.setControl(conn) {
					_ = conn.Close()
					return
				}
				s.readControlLoop(sess, conn)
			case streamKindFlow, streamKindResume:
				if !sess.supportsFlow {
					_ = conn.Close()
					return
				}
				s.acceptFlow(sess, conn, kind[0])
			case streamKindData:
				select {
				case s.dataAcceptCh <- inboundDataStream{peerID: sess.nodeID, conn: sess.dataStream(conn)}:
				case <-sess.done:
					_ = conn.Close()
				}
			default:
				_ = conn.Close()
			}
		}(wrapped)
	}
}

func (s *Service) readControlLoop(sess *peerSession, ctrl net.Conn) {
	defer sess.close()
	for {
		var msg controlMessage
		if err := readControlMessage(ctrl, &msg); err != nil {
			return
		}
		s.handleControlMessage(sess, msg)
	}
}
