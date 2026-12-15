//go:build with_gvisor

package meshtun

import (
	"context"
	"sync"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	tun "github.com/sagernet/sing-tun"
)

var _ tun.GVisorTun = (*externalTUN)(nil)

func (t *externalTUN) WritePacket(packet *stack.PacketBuffer) (int, error) {
	view := packet.ToView()
	defer view.Release()
	return t.Write(view.AsSlice())
}

func (t *externalTUN) NewEndpoint() (stack.LinkEndpoint, stack.NICOptions, error) {
	endpoint := channel.New(128, t.mtu, "")
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Add(2)
	t.closeEndpoint = func() { cancel(); endpoint.Close(); workers.Wait() }
	go func() {
		defer workers.Done()
		for {
			packet := endpoint.ReadContext(ctx)
			if packet == nil {
				return
			}
			_, err := t.WritePacket(packet)
			packet.DecRef()
			if err != nil {
				cancel()
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		data := make([]byte, 65535)
		for {
			n, err := t.Read(data)
			if err != nil {
				cancel()
				return
			}
			if n == 0 {
				continue
			}
			var protocol tcpip.NetworkProtocolNumber
			switch data[0] >> 4 {
			case 4:
				protocol = header.IPv4ProtocolNumber
			case 6:
				protocol = header.IPv6ProtocolNumber
			default:
				continue
			}
			packet := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(data[:n])})
			endpoint.InjectInbound(protocol, packet)
			packet.DecRef()
		}
	}()
	return endpoint, stack.NICOptions{}, nil
}
