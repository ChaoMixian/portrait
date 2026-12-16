package plugin

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// OpenStream routes a binary resource channel to its owning executor. A stream
// is session-scoped; reconnecting does not silently replay previously sent bytes.
func (m *Manager) OpenStream(ctx context.Context, id, channel string) (net.Conn, error) {
	plugin, node, key, err := splitResource(id)
	if err != nil {
		return nil, err
	}
	if !validID.MatchString(channel) {
		return nil, errors.New("invalid resource channel")
	}
	if node != m.opts.Self() {
		return m.opts.Dial(ctx, node, map[string]any{"op": "stream", "resource": id, "channel": channel})
	}
	m.mu.RLock()
	r := m.runners[plugin]
	m.mu.RUnlock()
	if r == nil || r.node != node {
		return nil, errors.New("resource executor unavailable")
	}
	r.mu.RLock()
	address := r.address
	r.mu.RUnlock()
	if address == "" {
		return nil, errors.New("resource executor unavailable")
	}
	target := strings.Replace(address, "http://", "ws://", 1) + "/stream?" + url.Values{"key": {key}, "channel": {channel}}.Encode()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second, Proxy: nil}
	ws, _, err := dialer.DialContext(ctx, target, http.Header{"Authorization": []string{"Bearer " + r.token}})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(1 << 20)
	conn := &socketStream{Conn: ws}
	conn.closeMu.Lock()
	stop := context.AfterFunc(r.ctx, func() { conn.Close() })
	conn.onClose = stop
	conn.closeMu.Unlock()
	return conn, nil
}

// socketStream preserves byte ordering across WebSocket message boundaries.
type socketStream struct {
	*websocket.Conn
	reader  io.Reader
	writeMu sync.Mutex
	once    sync.Once
	closeMu sync.Mutex
	onClose func() bool
}

func (s *socketStream) Read(p []byte) (int, error) {
	for {
		if s.reader == nil {
			kind, r, err := s.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				continue
			}
			s.reader = r
		}
		n, err := s.reader.Read(p)
		if err == io.EOF {
			s.reader = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}
func (s *socketStream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (s *socketStream) Close() error {
	var err error
	s.once.Do(func() {
		s.closeMu.Lock()
		defer s.closeMu.Unlock()
		if s.onClose != nil {
			s.onClose()
		}
		err = s.Conn.Close()
	})
	return err
}
func (s *socketStream) LocalAddr() net.Addr  { return s.UnderlyingConn().LocalAddr() }
func (s *socketStream) RemoteAddr() net.Addr { return s.UnderlyingConn().RemoteAddr() }
func (s *socketStream) SetDeadline(t time.Time) error {
	if err := s.SetReadDeadline(t); err != nil {
		return err
	}
	return s.SetWriteDeadline(t)
}
func relay(ctx context.Context, left, right net.Conn) {
	defer left.Close()
	defer right.Close()
	stop := context.AfterFunc(ctx, func() { left.Close(); right.Close() })
	defer stop()
	done := make(chan struct{})
	go func() { io.Copy(left, right); left.Close(); right.Close(); close(done) }()
	io.Copy(right, left)
	left.Close()
	right.Close()
	<-done
}
