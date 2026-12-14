//go:build linux

package wayland

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"golang.org/x/sys/unix"
)

// wl_shm format codes; every other format is its DRM fourcc.
const (
	shmARGB8888 = 0
	shmXRGB8888 = 1
)

const maxCaptureBuffers = 3

var bufferSerial atomic.Uint64

type shmBuffer struct {
	fd     int
	mem    []byte
	pool   uint32
	buffer uint32
	w, h   int
	format uint32
	stale  bool
	desc   capture.DMABuf
}

// WindowCapture streams one toplevel through ext-image-copy-capture. The
// compositor renders the window itself, so occlusion, other workspaces and
// moving the window do not affect the picture. It satisfies
// capture.Source; frames are memory DMABufs the encoders upload.
type WindowCapture struct {
	d       *Desktop
	source  uint32
	session uint32

	mu       sync.Mutex
	notify   chan struct{}
	width    int
	height   int
	formats  map[uint32]bool
	pendingW int
	pendingH int
	pendingF map[uint32]bool
	format   uint32
	haveCfg  bool
	bufs     []*shmBuffer
	frame    uint32
	inflight *shmBuffer
	ready    *shmBuffer
	held     *shmBuffer
	stopped  bool
	closed   bool
	timer    *time.Timer
	interval time.Duration
	started  time.Time
	damaged  bool
	shown    bool
}

// CaptureWindow starts capturing the window with the given identifier at
// up to fps pictures a second and waits until the compositor has described
// its buffers.
func (d *Desktop) CaptureWindow(id string, fps int) (*WindowCapture, error) {
	d.mu.Lock()
	t := d.byID[id]
	srcMgr, copyMgr, shm := d.toplevelSrc, d.copyCapture, d.shm
	d.mu.Unlock()
	if t == nil {
		return nil, errors.New("wayland: window not found")
	}
	if srcMgr == 0 || copyMgr == 0 || shm == 0 {
		return nil, errors.New("wayland: compositor does not offer window capture")
	}
	if fps <= 0 {
		fps = 60
	}
	c := &WindowCapture{
		d: d, notify: make(chan struct{}, 1), pendingF: map[uint32]bool{},
		interval: time.Second / time.Duration(fps),
	}
	c.source = d.conn.NewObject(nil)
	if err := d.conn.Request(srcMgr, 0, c.source, t.ext); err != nil {
		return nil, err
	}
	c.session = d.conn.NewObject(c.onSession)
	if err := d.conn.Request(copyMgr, 0, c.session, c.source, uint32(0)); err != nil {
		return nil, err
	}
	deadline := time.After(3 * time.Second)
	for {
		c.mu.Lock()
		ok, stopped := c.haveCfg, c.stopped
		c.mu.Unlock()
		if stopped {
			c.Close()
			return nil, errors.New("wayland: window capture was refused")
		}
		if ok {
			return c, nil
		}
		select {
		case <-c.notify:
		case <-deadline:
			c.Close()
			return nil, errors.New("wayland: compositor did not describe capture buffers")
		case <-d.conn.Done():
			return nil, ErrClosed
		}
	}
}

// Size is the current buffer size in pixels.
func (c *WindowCapture) Size() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.width, c.height
}

func (c *WindowCapture) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *WindowCapture) onSession(opcode uint16, ev *Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch opcode {
	case 0:
		c.pendingW, c.pendingH = int(ev.Uint()), int(ev.Uint())
	case 1:
		c.pendingF[ev.Uint()] = true
	case 4:
		format, ok := pickFormat(c.pendingF)
		c.pendingF = map[uint32]bool{}
		if !ok || c.pendingW <= 0 || c.pendingH <= 0 {
			c.stopped = true
			c.signal()
			return
		}
		if c.pendingW != c.width || c.pendingH != c.height || format != c.format {
			c.width, c.height, c.format = c.pendingW, c.pendingH, format
			for _, b := range c.bufs {
				b.stale = true
			}
			c.reapLocked()
		}
		c.haveCfg = true
		c.signal()
		c.kickLocked()
	case 5:
		c.stopped = true
		c.signal()
	}
}

func pickFormat(formats map[uint32]bool) (uint32, bool) {
	for _, f := range []uint32{shmXRGB8888, shmARGB8888, capture.FourccXBGR8888, capture.FourccABGR8888} {
		if formats[f] {
			return f, true
		}
	}
	return 0, false
}

func drmFourcc(shm uint32) uint32 {
	switch shm {
	case shmXRGB8888:
		return capture.FourccXRGB8888
	case shmARGB8888:
		return capture.FourccARGB8888
	}
	return shm
}

// reapLocked destroys stale buffers nobody is using.
func (c *WindowCapture) reapLocked() {
	kept := c.bufs[:0]
	for _, b := range c.bufs {
		if b.stale && b != c.inflight && b != c.ready && b != c.held {
			c.destroyBuffer(b)
			continue
		}
		kept = append(kept, b)
	}
	c.bufs = kept
}

func (c *WindowCapture) freeBufferLocked() (*shmBuffer, error) {
	for _, b := range c.bufs {
		if !b.stale && b != c.inflight && b != c.ready && b != c.held {
			return b, nil
		}
	}
	if len(c.bufs) >= maxCaptureBuffers {
		return nil, nil
	}
	b, err := c.newBuffer(c.width, c.height, c.format)
	if err != nil {
		return nil, err
	}
	c.bufs = append(c.bufs, b)
	return b, nil
}

// kickLocked starts the next capture when a buffer is free, no sooner than
// one frame interval after the previous one: compositors may complete a
// capture without new damage, and a copy per vblank is wasted work.
func (c *WindowCapture) kickLocked() {
	if c.closed || c.stopped || !c.haveCfg || c.frame != 0 || c.timer != nil {
		return
	}
	if wait := c.interval - time.Since(c.started); wait > 0 {
		c.later(wait)
		return
	}
	b, err := c.freeBufferLocked()
	if err != nil {
		c.stopped = true
		c.signal()
		return
	}
	if b == nil {
		return
	}
	conn := c.d.conn
	c.inflight = b
	c.started = time.Now()
	c.damaged = false
	frame := conn.NewObject(nil)
	c.frame = frame
	conn.SetHandler(frame, func(op uint16, ev *Event) { c.onFrame(frame, b, op, ev) })
	_ = conn.Request(c.session, 0, frame)
	_ = conn.Request(frame, 1, b.buffer)
	_ = conn.Request(frame, 2, int32(0), int32(0), int32(b.w), int32(b.h))
	_ = conn.Request(frame, 3)
}

func (c *WindowCapture) endFrameLocked(frame uint32) {
	_ = c.d.conn.Request(frame, 0)
	c.d.conn.Forget(frame)
	if c.frame == frame {
		c.frame = 0
	}
	c.inflight = nil
}

func (c *WindowCapture) onFrame(frame uint32, b *shmBuffer, opcode uint16, ev *Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch opcode {
	case 1:
		_, _ = ev.Int(), ev.Int()
		if w, h := ev.Int(), ev.Int(); w > 0 && h > 0 {
			c.damaged = true
		}
	case 3:
		c.endFrameLocked(frame)
		if c.damaged || !c.shown {
			c.ready = b
			c.shown = true
			c.signal()
		}
		c.reapLocked()
		c.kickLocked()
	case 4:
		reason := ev.Uint()
		c.endFrameLocked(frame)
		c.reapLocked()
		switch reason {
		case 2:
			c.stopped = true
			c.signal()
		case 1:
			// New buffer constraints follow; their done event restarts us.
		default:
			c.later(100 * time.Millisecond)
		}
	}
}

// later retries kickLocked after d.
func (c *WindowCapture) later(d time.Duration) {
	if c.timer != nil || c.closed {
		return
	}
	c.timer = time.AfterFunc(d, func() {
		c.mu.Lock()
		c.timer = nil
		c.kickLocked()
		c.mu.Unlock()
	})
}

// Next waits for a new picture of the window.
func (c *WindowCapture) Next(timeout time.Duration) (capture.Frame, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return capture.Frame{}, ErrClosed
		}
		if c.ready != nil {
			if c.held != nil {
				c.held = nil
			}
			b := c.ready
			c.ready = nil
			c.held = b
			c.reapLocked()
			c.kickLocked()
			c.mu.Unlock()
			return capture.Frame{
				Surface: b.desc.Handle(),
				Format:  capture.FormatBGRA8,
				Width:   b.w,
				Height:  b.h,
			}, nil
		}
		if c.stopped {
			c.mu.Unlock()
			return capture.Frame{}, capture.ErrAccessLost
		}
		c.mu.Unlock()
		select {
		case <-c.notify:
		case <-timer.C:
			return capture.Frame{}, capture.ErrTimeout
		case <-c.d.conn.Done():
			return capture.Frame{}, capture.ErrAccessLost
		}
	}
}

// Release hands the last picture's buffer back for capturing.
func (c *WindowCapture) Release() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = nil
	c.reapLocked()
	c.kickLocked()
	return nil
}

// Close ends the capture session and frees its buffers.
func (c *WindowCapture) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	conn := c.d.conn
	if c.frame != 0 {
		c.endFrameLocked(c.frame)
	}
	if c.session != 0 {
		_ = conn.Request(c.session, 1)
		conn.Forget(c.session)
	}
	if c.source != 0 {
		_ = conn.Request(c.source, 0)
		conn.Forget(c.source)
	}
	c.inflight, c.ready, c.held = nil, nil, nil
	for _, b := range c.bufs {
		c.destroyBuffer(b)
	}
	c.bufs = nil
	c.signal()
	return nil
}

func (c *WindowCapture) newBuffer(w, h int, format uint32) (*shmBuffer, error) {
	stride := w * 4
	size := stride * h
	fd, err := unix.MemfdCreate("portrait-window", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("wayland: memfd: %w", err)
	}
	if err := unix.Ftruncate(fd, int64(size)); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("wayland: memfd: %w", err)
	}
	mem, err := unix.Mmap(fd, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("wayland: mmap: %w", err)
	}
	conn := c.d.conn
	b := &shmBuffer{fd: fd, mem: mem, w: w, h: h, format: format}
	b.pool = conn.NewObject(nil)
	if err := conn.Request(c.d.shm, 0, b.pool, FD(fd), int32(size)); err != nil {
		c.destroyBuffer(b)
		return nil, err
	}
	b.buffer = conn.NewObject(nil)
	if err := conn.Request(b.pool, 0, b.buffer, int32(0), int32(w), int32(h), int32(stride), format); err != nil {
		c.destroyBuffer(b)
		return nil, err
	}
	b.desc = capture.DMABuf{
		Fourcc:   drmFourcc(format),
		Modifier: capture.ModifierLinear,
		Width:    w,
		Height:   h,
		Planes:   1,
		Memory:   true,
		Serial:   bufferSerial.Add(1),
	}
	b.desc.FDs[0] = int32(fd)
	b.desc.Pitches[0] = uint32(stride)
	b.desc.CPU[0] = unsafe.Pointer(&mem[0])
	return b, nil
}

func (c *WindowCapture) destroyBuffer(b *shmBuffer) {
	conn := c.d.conn
	if b.buffer != 0 {
		_ = conn.Request(b.buffer, 0)
		conn.Forget(b.buffer)
		b.buffer = 0
	}
	if b.pool != 0 {
		_ = conn.Request(b.pool, 1)
		conn.Forget(b.pool)
		b.pool = 0
	}
	if b.mem != nil {
		_ = unix.Munmap(b.mem)
		b.mem = nil
	}
	if b.fd > 0 {
		_ = unix.Close(b.fd)
		b.fd = -1
	}
}
