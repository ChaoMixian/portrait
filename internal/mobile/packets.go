package mobile

import (
	"io"
	"sync"
)

// PacketFlow adapts NetworkExtension's packet API without private utun FDs.
// Bounded queues provide backpressure and Close unblocks every pending call.
type PacketFlow struct {
	in   chan []byte
	out  chan []byte
	done chan struct{}
	once sync.Once
}

func NewPacketFlow() *PacketFlow {
	return &PacketFlow{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
}
func (p *PacketFlow) Close() error                   { p.once.Do(func() { close(p.done) }); return nil }
func (p *PacketFlow) Read(dst []byte) (int, error)   { return p.receive(p.in, dst) }
func (p *PacketFlow) Write(src []byte) (int, error)  { return p.send(p.out, src) }
func (p *PacketFlow) Input(src []byte) (int, error)  { return p.send(p.in, src) }
func (p *PacketFlow) Output(dst []byte) (int, error) { return p.receive(p.out, dst) }
func (p *PacketFlow) send(queue chan []byte, src []byte) (int, error) {
	if len(src) == 0 || len(src) > 65535 {
		return 0, io.ErrShortBuffer
	}
	copyOfPacket := append([]byte(nil), src...)
	select {
	case <-p.done:
		return 0, io.EOF
	default:
	}
	select {
	case <-p.done:
		return 0, io.EOF
	case queue <- copyOfPacket:
		return len(src), nil
	}
}
func (p *PacketFlow) receive(queue chan []byte, dst []byte) (int, error) {
	select {
	case <-p.done:
		return 0, io.EOF
	default:
	}
	select {
	case <-p.done:
		return 0, io.EOF
	case packet := <-queue:
		if len(dst) < len(packet) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, packet), nil
	}
}

func (p *PacketFlow) Closed() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
