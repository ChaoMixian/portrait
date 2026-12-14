//go:build linux

// Package wayland is a small pure-Go Wayland client: just enough of the wire
// protocol to enumerate, activate and capture toplevels of the user's
// compositor without linking libwayland.
package wayland

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// ErrClosed reports that the compositor connection has gone away.
var ErrClosed = errors.New("wayland: connection closed")

// Handler receives one event addressed to an object.
type Handler func(opcode uint16, ev *Event)

// Conn is a client connection. Events are dispatched sequentially on a
// reader goroutine; requests may be sent from any goroutine.
type Conn struct {
	sock *net.UnixConn

	wmu sync.Mutex

	mu       sync.Mutex
	handlers map[uint32]Handler
	nextID   uint32
	freeIDs  []uint32
	err      error

	dead chan struct{}
}

const displayID = 1

// SocketPath resolves the compositor socket from the environment.
func SocketPath() (string, error) {
	name := os.Getenv("WAYLAND_DISPLAY")
	if name == "" {
		return "", errors.New("wayland: WAYLAND_DISPLAY is not set")
	}
	if filepath.IsAbs(name) {
		return name, nil
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return "", errors.New("wayland: XDG_RUNTIME_DIR is not set")
	}
	return filepath.Join(dir, name), nil
}

// Dial connects to the compositor named by WAYLAND_DISPLAY.
func Dial() (*Conn, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	sock, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("wayland: %w", err)
	}
	c := &Conn{
		sock:     sock,
		handlers: map[uint32]Handler{},
		nextID:   displayID + 1,
		dead:     make(chan struct{}),
	}
	c.handlers[displayID] = c.onDisplay
	go c.readLoop()
	return c, nil
}

// Done is closed once the connection fails or is closed.
func (c *Conn) Done() <-chan struct{} { return c.dead }

// Err is the reason the connection ended, nil while alive.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close tears the connection down.
func (c *Conn) Close() error {
	c.fail(ErrClosed)
	return nil
}

func (c *Conn) fail(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	c.mu.Unlock()
	_ = c.sock.Close()
	close(c.dead)
}

// NewObject allocates a client object id and registers its handler.
func (c *Conn) NewObject(h Handler) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var id uint32
	if n := len(c.freeIDs); n > 0 {
		id = c.freeIDs[n-1]
		c.freeIDs = c.freeIDs[:n-1]
	} else {
		id = c.nextID
		c.nextID++
	}
	if h != nil {
		c.handlers[id] = h
	}
	return id
}

// SetHandler replaces the handler of an object (server-created ids too).
func (c *Conn) SetHandler(id uint32, h Handler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h == nil {
		delete(c.handlers, id)
		return
	}
	c.handlers[id] = h
}

// Forget drops an object's handler after a destructor request; the id is
// recycled once the compositor confirms with wl_display.delete_id.
func (c *Conn) Forget(id uint32) { c.SetHandler(id, nil) }

// Request sends one request. Arguments are encoded by their Go type:
// uint32/int32/float64(fixed)/string/[]byte(array)/FD.
func (c *Conn) Request(object uint32, opcode uint16, args ...any) error {
	var body []byte
	var fds []int
	for _, a := range args {
		switch v := a.(type) {
		case uint32:
			body = binary.LittleEndian.AppendUint32(body, v)
		case int32:
			body = binary.LittleEndian.AppendUint32(body, uint32(v))
		case int:
			body = binary.LittleEndian.AppendUint32(body, uint32(int32(v)))
		case float64:
			body = binary.LittleEndian.AppendUint32(body, uint32(int32(math.Round(v*256))))
		case string:
			body = appendBlob(body, append([]byte(v), 0))
		case []byte:
			body = appendBlob(body, v)
		case FD:
			fds = append(fds, int(v))
		default:
			return fmt.Errorf("wayland: unsupported argument %T", a)
		}
	}
	size := 8 + len(body)
	if size > 0xffff {
		return errors.New("wayland: request too large")
	}
	msg := make([]byte, 8, size)
	binary.LittleEndian.PutUint32(msg[0:], object)
	binary.LittleEndian.PutUint32(msg[4:], uint32(size)<<16|uint32(opcode))
	msg = append(msg, body...)

	c.wmu.Lock()
	defer c.wmu.Unlock()
	select {
	case <-c.dead:
		return ErrClosed
	default:
	}
	var oob []byte
	if len(fds) > 0 {
		oob = syscall.UnixRights(fds...)
	}
	if _, _, err := c.sock.WriteMsgUnix(msg, oob, nil); err != nil {
		c.fail(err)
		return err
	}
	return nil
}

// FD marks a file descriptor argument.
type FD int

func appendBlob(b, data []byte) []byte {
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	b = append(b, data...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// Sync performs a roundtrip: it returns once the compositor has processed
// every request sent before it and delivered the resulting events.
func (c *Conn) Sync() error {
	done := make(chan struct{})
	var once sync.Once
	id := c.NewObject(func(uint16, *Event) { once.Do(func() { close(done) }) })
	if err := c.Request(displayID, 0, id); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-c.dead:
		return c.Err()
	}
}

// GetRegistry creates the registry; its handler receives global events.
func (c *Conn) GetRegistry(h Handler) (uint32, error) {
	id := c.NewObject(h)
	return id, c.Request(displayID, 1, id)
}

// Bind binds a global announced on registry.
func (c *Conn) Bind(registry, name uint32, iface string, version uint32, h Handler) (uint32, error) {
	id := c.NewObject(h)
	return id, c.Request(registry, 0, name, iface, version, id)
}

func (c *Conn) onDisplay(opcode uint16, ev *Event) {
	switch opcode {
	case 0:
		obj, code, msg := ev.Uint(), ev.Uint(), ev.String()
		c.fail(fmt.Errorf("wayland: protocol error on object %d (code %d): %s", obj, code, msg))
	case 1:
		id := ev.Uint()
		c.mu.Lock()
		delete(c.handlers, id)
		if id > displayID && id < 0xff000000 {
			c.freeIDs = append(c.freeIDs, id)
		}
		c.mu.Unlock()
	}
}

func (c *Conn) readLoop() {
	buf := make([]byte, 0, 64<<10)
	chunk := make([]byte, 32<<10)
	oob := make([]byte, syscall.CmsgSpace(28*4))
	for {
		n, oobn, _, _, err := c.sock.ReadMsgUnix(chunk, oob)
		if oobn > 0 {
			closeRights(oob[:oobn])
		}
		if err != nil {
			c.fail(fmt.Errorf("wayland: %w", err))
			return
		}
		buf = append(buf, chunk[:n]...)
		for len(buf) >= 8 {
			object := binary.LittleEndian.Uint32(buf[0:])
			word := binary.LittleEndian.Uint32(buf[4:])
			size := int(word >> 16)
			if size < 8 {
				c.fail(errors.New("wayland: malformed event"))
				return
			}
			if len(buf) < size {
				break
			}
			c.mu.Lock()
			h := c.handlers[object]
			c.mu.Unlock()
			if h != nil {
				h(uint16(word&0xffff), &Event{data: buf[8:size]})
			}
			buf = buf[size:]
		}
		if len(buf) == 0 {
			buf = buf[:0:cap(buf)]
		} else if cap(buf)-len(buf) < len(chunk) {
			buf = append(make([]byte, 0, cap(buf)*2), buf...)
		}
	}
}

// closeRights closes descriptors the compositor passed us; none of the
// events this client listens to carry one it needs.
func closeRights(oob []byte) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, m := range msgs {
		fds, err := syscall.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			_ = syscall.Close(fd)
		}
	}
}

// Event decodes one event's arguments in order.
type Event struct {
	data []byte
	off  int
}

func (e *Event) word() uint32 {
	if e.off+4 > len(e.data) {
		e.off = len(e.data)
		return 0
	}
	v := binary.LittleEndian.Uint32(e.data[e.off:])
	e.off += 4
	return v
}

// Uint reads a uint, object or new_id argument.
func (e *Event) Uint() uint32 { return e.word() }

// Int reads an int argument.
func (e *Event) Int() int32 { return int32(e.word()) }

// Array reads an array argument; the slice aliases the read buffer.
func (e *Event) Array() []byte {
	n := int(e.word())
	if n == 0 {
		return nil
	}
	end := e.off + n
	if end > len(e.data) {
		e.off = len(e.data)
		return nil
	}
	out := e.data[e.off:end]
	e.off = (end + 3) &^ 3
	return out
}

// String reads a string argument.
func (e *Event) String() string {
	b := e.Array()
	if len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return string(b)
}
