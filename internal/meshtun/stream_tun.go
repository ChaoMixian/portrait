package meshtun

import (
	"sync"
	"sync/atomic"

	"github.com/sagernet/sing-tun"

	"portrait/internal/tunhelper"
)

// streamTUN adapts a PacketStream backed by the Windows privileged TUN helper
// service into a sing-tun tun.Tun so the packet stack runs unprivileged.
type streamTUN struct {
	name   string
	stream *tunhelper.PacketStream
	health *tunHealth
	closed atomic.Bool
}

var _ tun.Tun = (*streamTUN)(nil)

type tunHealth struct {
	dead atomic.Bool
	mu   sync.Mutex
	last error
}

func (h *tunHealth) fail(err error) {
	if h == nil || err == nil {
		return
	}
	h.mu.Lock()
	if h.last == nil {
		h.last = err
	}
	h.mu.Unlock()
	h.dead.Store(true)
}

func (h *tunHealth) err() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

func newStreamTUN(name string, stream *tunhelper.PacketStream, health *tunHealth) *streamTUN {
	return &streamTUN{name: name, stream: stream, health: health}
}

func (t *streamTUN) Name() (string, error) { return t.name, nil }
func (t *streamTUN) Start() error          { return nil }
func (t *streamTUN) Close() error {
	t.closed.Store(true)
	return t.stream.Close()
}
func (t *streamTUN) UpdateRouteOptions(tun.Options) error { return nil }
func (t *streamTUN) Read(p []byte) (int, error) {
	n, err := t.stream.ReadPacket(p)
	if err != nil && !t.closed.Load() {
		t.health.fail(err)
	}
	return n, err
}
func (t *streamTUN) Write(p []byte) (int, error) {
	n, err := t.stream.WritePacket(p)
	if err != nil && !t.closed.Load() {
		t.health.fail(err)
	}
	return n, err
}
