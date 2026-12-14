package transport

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/topology"
)

const (
	meshALPN = "portrait/1"

	streamKindControl byte = 0x01
	streamKindData    byte = 0x02

	maxControlFrameBytes = 16 << 20
	// controlWriteTimeout bounds a single control frame write so a peer that
	// stops reading drops its session instead of wedging every sender.
	controlWriteTimeout = 10 * time.Second

	ctrlDigest      = "digest"
	ctrlWant        = "want"
	ctrlEntries     = "entries"
	ctrlTelemetry   = "telemetry"
	ctrlCallMeMaybe = "call_me_maybe"
	ctrlPing        = "ping"
	ctrlPong        = "pong"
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

func (c *quicStreamConn) Close() error {
	err := c.Stream.Close()
	c.Stream.CancelRead(0)
	return err
}

type peerSession struct {
	nodeID   string
	outbound bool
	since    time.Time
	conn     *quic.Conn

	ctrlMu    sync.Mutex
	ctrl      net.Conn
	ctrlReady chan struct{}
	ctrlOnce  sync.Once
	writeMu   sync.Mutex

	rttMs     atomic.Int64
	closeOnce sync.Once
	done      chan struct{}
}

func newPeerSession(nodeID string, outbound bool, conn *quic.Conn) *peerSession {
	return &peerSession{
		nodeID:    nodeID,
		outbound:  outbound,
		since:     time.Now(),
		conn:      conn,
		ctrlReady: make(chan struct{}),
		done:      make(chan struct{}),
	}
}

func (p *peerSession) setControl(stream net.Conn) bool {
	assigned := false
	p.ctrlOnce.Do(func() {
		p.ctrlMu.Lock()
		p.ctrl = stream
		p.ctrlMu.Unlock()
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
	case <-p.conn.Context().Done():
		return true
	default:
		return false
	}
}

func (p *peerSession) close() {
	p.closeOnce.Do(func() {
		close(p.done)
		p.ctrlMu.Lock()
		ctrl := p.ctrl
		p.ctrlMu.Unlock()
		if ctrl != nil {
			_ = ctrl.Close()
		}
		_ = p.conn.CloseWithError(0, "session closed")
	})
}

func (p *peerSession) send(msg controlMessage) error {
	select {
	case <-p.ctrlReady:
	case <-p.done:
		return net.ErrClosed
	case <-p.conn.Context().Done():
		return net.ErrClosed
	case <-time.After(3 * time.Second):
		return errors.New("transport: control stream not ready")
	}

	p.ctrlMu.Lock()
	ctrl := p.ctrl
	p.ctrlMu.Unlock()
	if ctrl == nil {
		return net.ErrClosed
	}

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.isClosed() {
		return net.ErrClosed
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
	if err := writeControlMessage(ctrl, msg); err != nil {
		go p.close()
		return err
	}
	return nil
}

func (p *peerSession) openDataStream(ctx context.Context) (net.Conn, error) {
	if p.isClosed() {
		return nil, net.ErrClosed
	}
	stream, err := p.conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	wrapped := &quicStreamConn{
		Stream:     stream,
		localAddr:  p.conn.LocalAddr(),
		remoteAddr: p.conn.RemoteAddr(),
	}
	if _, err := wrapped.Write([]byte{streamKindData}); err != nil {
		_ = wrapped.Close()
		return nil, err
	}
	return wrapped, nil
}

func writeControlMessage(w io.Writer, msg controlMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(payload) > maxControlFrameBytes {
		return errors.New("transport: control frame too large")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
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
	sess := newPeerSession(peerID, false, conn)
	if !s.registerSession(sess) {
		return
	}
	s.serveSession(sess)
}

func (s *Service) dialPeerQUIC(ctx context.Context, peerID string) error {
	if peerID == "" || peerID == s.opts.Identity.NodeID {
		return errors.New("transport: invalid peer id")
	}
	if s.closed.Load() || s.quicTransport == nil {
		return net.ErrClosed
	}

	for {
		if s.liveSession(peerID) != nil {
			return nil
		}
		s.mu.Lock()
		if existing, ok := s.peers[peerID]; ok && !existing.isClosed() {
			s.mu.Unlock()
			return nil
		}
		if waitCh, busy := s.dialing[peerID]; busy {
			s.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
				return net.ErrClosed
			}
		}
		doneCh := make(chan struct{})
		s.dialing[peerID] = doneCh
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.dialing, peerID)
			s.mu.Unlock()
			close(doneCh)
		}()
		break
	}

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

	ctrlRaw, err := conn.OpenStreamSync(ctx)
	if err != nil {
		_ = conn.CloseWithError(1, "open control stream failed")
		return err
	}
	ctrlConn := &quicStreamConn{
		Stream:     ctrlRaw,
		localAddr:  conn.LocalAddr(),
		remoteAddr: conn.RemoteAddr(),
	}
	if _, err := ctrlConn.Write([]byte{streamKindControl}); err != nil {
		_ = ctrlConn.Close()
		_ = conn.CloseWithError(1, "write control stream header failed")
		return err
	}

	sess := newPeerSession(peerID, true, conn)
	sess.setControl(ctrlConn)

	if !s.registerSession(sess) {
		return nil
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.serveSession(sess)
	}()
	return nil
}

func (s *Service) isPreferredDirection(peerID string, outbound bool) bool {
	if s.opts.Identity.NodeID < peerID {
		return outbound
	}
	return !outbound
}

func (s *Service) registerSession(sess *peerSession) bool {
	if s.closed.Load() {
		sess.close()
		return false
	}

	peerID := sess.nodeID
	var replaced *peerSession

	s.mu.Lock()
	if existing, ok := s.peers[peerID]; ok && !existing.isClosed() {
		keepNew := false
		if sess.outbound == existing.outbound {
			// Inbound re-dial replaces stale peer session (e.g. peer restarted);
			// keep existing live outbound session to avoid redundant churn.
			keepNew = !sess.outbound
		} else {
			// Simultaneous dial glare: deterministic tie-break on NodeID.
			keepNew = s.isPreferredDirection(peerID, sess.outbound)
		}
		if !keepNew {
			s.mu.Unlock()
			sess.close()
			return false
		}
		replaced = existing
	}
	s.peers[peerID] = sess
	s.mu.Unlock()

	if replaced != nil {
		replaced.close()
	}
	s.notifyStatus()
	return true
}

func (s *Service) serveSession(sess *peerSession) {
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
	go func() {
		_ = sess.send(controlMessage{
			Type:   ctrlDigest,
			Digest: s.opts.CRDT.Digest(),
		})
		s.sendLocalTelemetryToPeer(sess)
		s.sendCallMeMaybe(peerID)
	}()

	s.acceptStreamsLoop(sess, &subWG)

	sess.close()
	subWG.Wait()

	removed := false
	s.mu.Lock()
	if cur, ok := s.peers[peerID]; ok && cur == sess {
		delete(s.peers, peerID)
		removed = true
	}
	s.mu.Unlock()
	if removed {
		s.notifyStatus()
		if !s.closed.Load() {
			s.triggerDial()
		}
	}
}

func (s *Service) acceptStreamsLoop(sess *peerSession, subWG *sync.WaitGroup) {
	for {
		stream, err := sess.conn.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		wrapped := &quicStreamConn{
			Stream:     stream,
			localAddr:  sess.conn.LocalAddr(),
			remoteAddr: sess.conn.RemoteAddr(),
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
			case streamKindData:
				select {
				case s.dataAcceptCh <- inboundDataStream{peerID: sess.nodeID, conn: conn}:
				case <-s.done:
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
