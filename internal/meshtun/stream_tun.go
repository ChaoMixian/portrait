package meshtun

import (
	"github.com/sagernet/sing-tun"

	"portrait/internal/tunhelper"
)

// streamTUN adapts a PacketStream backed by the Windows privileged TUN helper
// service into a sing-tun tun.Tun so the packet stack runs unprivileged.
type streamTUN struct {
	name   string
	stream *tunhelper.PacketStream
}

var _ tun.Tun = (*streamTUN)(nil)

func newStreamTUN(name string, stream *tunhelper.PacketStream) *streamTUN {
	return &streamTUN{name: name, stream: stream}
}

func (t *streamTUN) Name() (string, error)                { return t.name, nil }
func (t *streamTUN) Start() error                         { return nil }
func (t *streamTUN) Close() error                         { return t.stream.Close() }
func (t *streamTUN) UpdateRouteOptions(tun.Options) error { return nil }
func (t *streamTUN) Read(p []byte) (int, error)           { return t.stream.ReadPacket(p) }
func (t *streamTUN) Write(p []byte) (int, error)          { return t.stream.WritePacket(p) }
