package overlay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

const (
	maxRouteHops     = 6
	maxRelays        = 3
	maxHeaderSize    = 1 << 20
	udpIdleTimeout   = 60 * time.Second
	udpFrameMaxBytes = 65535
)

type requestHeader struct {
	MeshTransport topology.MeshTransport `json:"meshTransport,omitempty"`
	Path          []string               `json:"path"`
	Network       string                 `json:"network"`
	Address       string                 `json:"address"`
	Hops          int                    `json:"hops"`
	// Args carries service parameters when Network is NetworkService.
	Args json.RawMessage `json:"args,omitempty"`
	// Origin is the node that opened a service request.
	Origin  string   `json:"origin,omitempty"`
	Visited []string `json:"visited,omitempty"`
}

func (e *Engine) sendPath(ctx context.Context, path []string, req requestHeader) (net.Conn, error) {
	if len(path) == 0 {
		return nil, errors.New("overlay: empty path")
	}
	if e.transport == nil {
		return nil, fmt.Errorf("overlay: no route to %s", path[0])
	}
	// Most requests succeed on the first hop. Avoid taking a mesh snapshot
	// or sorting fallback peers until the direct open actually fails.
	stream, err := e.transport.OpenStreamWithTransport(ctx, path[0], req.MeshTransport)
	req.Path = path[1:]
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if req.Hops >= maxRouteHops {
			return nil, err
		}
		req.Path = path
		for _, id := range e.relayCandidates(path, req.Visited) {
			stream, err = e.transport.OpenStreamWithTransport(ctx, id, req.MeshTransport)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if err != nil {
			return nil, err
		}
	}
	req.Visited = append(req.Visited, e.selfNodeID())
	if deadline, ok := ctx.Deadline(); ok {
		_ = stream.SetDeadline(deadline)
	}
	// Once dispatched an application request can have side effects, even if
	// its response is lost. Only retry failures to open a carrier above.
	if err = writeRequest(stream, req); err == nil {
		err = readResponse(stream)
	}
	_ = stream.SetDeadline(time.Time{})
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	return stream, nil
}

func (e *Engine) relayCandidates(path, visited []string) []string {
	excluded := make(map[string]bool, len(path)+len(visited)+1)
	excluded[e.selfNodeID()] = true
	for _, id := range path {
		excluded[id] = true
	}
	for _, id := range visited {
		excluded[id] = true
	}
	var connected []string
	if ranked, ok := e.transport.(interface{ RelayPeers(string) []string }); ok {
		connected = ranked.RelayPeers(path[0])
	} else {
		connected = e.transport.ConnectedPeers()
	}
	out := make([]string, 0, maxRelays)
	for _, id := range connected {
		if excluded[id] {
			continue
		}
		out = append(out, id)
		if len(out) == maxRelays {
			break
		}
	}
	return out
}

func (e *Engine) handleRequest(stream net.Conn) {
	defer stream.Close()
	if !e.trackConn(stream) {
		return
	}
	defer e.untrackConn(stream)
	req, err := readRequest(stream)
	if err != nil {
		_ = writeError(stream, err)
		return
	}
	if !req.MeshTransport.Valid() {
		_ = writeError(stream, errors.New("overlay: invalid mesh transport"))
		return
	}
	if req.Hops < 0 || req.Hops > maxRouteHops || len(req.Visited) > maxRouteHops+1 {
		_ = writeError(stream, errors.New("overlay: hop limit exceeded"))
		return
	}
	if req.Network != "tcp" && req.Network != "udp" && req.Network != NetworkService {
		_ = writeError(stream, fmt.Errorf("overlay: unsupported network %q", req.Network))
		return
	}
	if req.Address == "" {
		_ = writeError(stream, errors.New("overlay: empty address"))
		return
	}
	req.Path = e.cleanRequestPath(req.Path)
	if len(req.Path) == 0 {
		if req.Network == NetworkService {
			e.handleServiceFinal(stream, req)
			return
		}
		if req.Network == "udp" {
			e.handleUDPFinal(stream, req)
			return
		}
		e.handleTCPFinal(stream, req)
		return
	}
	if req.Hops >= maxRouteHops {
		_ = writeError(stream, errors.New("overlay: hop limit exceeded"))
		return
	}
	e.handleForward(stream, req)
}

func (e *Engine) cleanRequestPath(path []string) []string {
	out := make([]string, 0, len(path))
	seen := make(map[string]struct{}, len(path))
	for _, id := range path {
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

func (e *Engine) handleForward(stream net.Conn, req requestHeader) {
	// Each forwarding node counts once, whether explicit or automatically selected.
	req.Hops++
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	next, err := e.sendPath(ctx, req.Path, req)
	if err != nil {
		_ = writeError(stream, err)
		return
	}
	defer next.Close()
	if err := writeOK(stream); err != nil {
		return
	}
	e.relayRaw(stream, next)
}

func (e *Engine) handleTCPFinal(stream net.Conn, req requestHeader) {
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(e.ctx, "tcp", req.Address)
	if err != nil {
		_ = writeError(stream, err)
		return
	}
	defer conn.Close()
	if err := writeOK(stream); err != nil {
		return
	}
	e.relayRaw(stream, conn)
}

func (e *Engine) handleUDPFinal(stream net.Conn, req requestHeader) {
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(e.ctx, "udp", req.Address)
	if err != nil {
		_ = writeError(stream, err)
		return
	}
	defer conn.Close()
	if err := writeOK(stream); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())
	go func() {
		buf := make([]byte, udpFrameMaxBytes)
		for {
			n, err := readDatagram(stream, buf)
			if err != nil {
				done <- struct{}{}
				return
			}
			if _, err = conn.Write(buf[:n]); err != nil {
				done <- struct{}{}
				return
			}
			lastActivity.Store(time.Now().UnixNano())
		}
	}()
	go func() {
		buf := make([]byte, udpFrameMaxBytes)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, err := conn.Read(buf)
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					if time.Since(time.Unix(0, lastActivity.Load())) <= udpIdleTimeout {
						continue
					}
				}
				done <- struct{}{}
				return
			}
			if err = writeDatagram(stream, buf[:n]); err != nil {
				done <- struct{}{}
				return
			}
			lastActivity.Store(time.Now().UnixNano())
		}
	}()
	<-done
	_ = conn.Close()
}

func (e *Engine) relayRaw(a, b net.Conn) {
	pipeBoth(a, b, nil, nil)
}

func pipeBoth(a, b net.Conn, aToB, bToA *atomic.Int64) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = copyMetered(b, a, aToB)
		done <- struct{}{}
	}()
	go func() {
		_, _ = copyMetered(a, b, bToA)
		done <- struct{}{}
	}()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

var copyBuffers = sync.Pool{New: func() any { return new([32 << 10]byte) }}

func copyMetered(dst, src net.Conn, counter *atomic.Int64) (int64, error) {
	if counter == nil {
		if stream, ok := src.(io.WriterTo); ok {
			return stream.WriteTo(dst)
		}
	}
	buf := copyBuffers.Get().(*[32 << 10]byte)
	defer copyBuffers.Put(buf)
	var total int64
	for {
		n, readErr := src.Read(buf[:])
		if n > 0 {
			if err := writeFull(dst, buf[:n]); err != nil {
				return total, err
			}
			total += int64(n)
			if counter != nil {
				counter.Add(int64(n))
			}
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

func writeRequest(w io.Writer, req requestHeader) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(payload) > maxHeaderSize {
		return errors.New("overlay: request header too large")
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame, uint32(len(payload)))
	copy(frame[4:], payload)
	return writeFull(w, frame)
}

func readRequest(r io.Reader) (requestHeader, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return requestHeader{}, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > maxHeaderSize {
		return requestHeader{}, errors.New("overlay: invalid request header size")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return requestHeader{}, err
	}
	var req requestHeader
	if err := json.Unmarshal(payload, &req); err != nil {
		return requestHeader{}, err
	}
	return req, nil
}

func writeOK(w io.Writer) error {
	var status [1]byte
	return writeFull(w, status[:])
}

func writeError(w io.Writer, err error) error {
	msg := []byte(err.Error())
	if len(msg) > 65535 {
		msg = msg[:65535]
	}
	var status [1]byte
	status[0] = 1
	if writeErr := writeFull(w, status[:]); writeErr != nil {
		return writeErr
	}
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(msg)))
	if writeErr := writeFull(w, size[:]); writeErr != nil {
		return writeErr
	}
	return writeFull(w, msg)
}

func readResponse(r io.Reader) error {
	var status [1]byte
	if _, err := io.ReadFull(r, status[:]); err != nil {
		return err
	}
	if status[0] == 0 {
		return nil
	}
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n == 0 {
		return errors.New("overlay: remote dial failed")
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r, msg); err != nil {
		return err
	}
	return errors.New(string(msg))
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func writeDatagram(w io.Writer, p []byte) error {
	if len(p) > udpFrameMaxBytes {
		return errors.New("overlay: datagram too large")
	}
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(p)))
	if err := writeFull(w, size[:]); err != nil {
		return err
	}
	return writeFull(w, p)
}

func readDatagram(r io.Reader, buf []byte) (int, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(size[:]))
	if n > len(buf) {
		discard := make([]byte, n)
		if _, err := io.ReadFull(r, discard); err != nil {
			return 0, err
		}
		return len(buf), nil
	}
	if n == 0 {
		return 0, nil
	}
	if _, err := io.ReadFull(r, buf[:n]); err != nil {
		return 0, err
	}
	return n, nil
}

type framedUDPConn struct {
	net.Conn
}

func (c *framedUDPConn) Read(p []byte) (int, error) {
	return readDatagram(c.Conn, p)
}

func (c *framedUDPConn) Write(p []byte) (int, error) {
	if err := writeDatagram(c.Conn, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
