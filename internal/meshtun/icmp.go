package meshtun

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing-tun/gtcpip/header"
)

const (
	defaultPingTimeout  = 5 * time.Second
	maxConcurrentPings  = 64
	defaultICMPReplyTTL = 64
)

// icmpPort implements tun.Port to handle cross-node IPv4 ICMP echo requests by
// probing the remote peer over the mesh overlay and injecting a real echo reply
// once the round-trip succeeds.
type icmpPort struct {
	ctx     context.Context
	cancel  context.CancelFunc
	self    netip.Addr
	mtu     uint32
	pinger  Pinger
	resolve Resolver
	sem     chan struct{}

	mu         sync.RWMutex
	returnPath tun.Return
}

func newICMPPort(parent context.Context, self netip.Addr, mtu uint32, pinger Pinger, resolve Resolver) *icmpPort {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &icmpPort{
		ctx:     ctx,
		cancel:  cancel,
		self:    self.Unmap(),
		mtu:     mtu,
		pinger:  pinger,
		resolve: resolve,
		sem:     make(chan struct{}, maxConcurrentPings),
	}
}

func (p *icmpPort) PortAddresses() (netip.Addr, netip.Addr) {
	return p.self, netip.Addr{}
}

func (p *icmpPort) PortMTU() uint32 {
	return p.mtu
}

func (p *icmpPort) AttachReturn(ret tun.Return) error {
	p.mu.Lock()
	p.returnPath = ret
	p.mu.Unlock()
	return nil
}

func (p *icmpPort) DetachReturn(ret tun.Return) error {
	p.mu.Lock()
	if p.returnPath == ret {
		p.returnPath = nil
	}
	p.mu.Unlock()
	return nil
}

func (p *icmpPort) currentReturn() tun.Return {
	p.mu.RLock()
	ret := p.returnPath
	p.mu.RUnlock()
	return ret
}

func (p *icmpPort) Close() {
	p.cancel()
	p.mu.Lock()
	p.returnPath = nil
	p.mu.Unlock()
}

func (p *icmpPort) WritePackets(packets [][]byte) error {
	if p.pinger == nil || p.resolve == nil {
		return nil
	}
	for _, raw := range packets {
		if len(raw) < header.IPv4MinimumSize || header.IPVersion(raw) != header.IPv4Version {
			continue
		}
		ipHdr := header.IPv4(raw)
		if !ipHdr.IsValid(len(raw)) || ipHdr.TransportProtocol() != header.ICMPv4ProtocolNumber {
			continue
		}
		if ipHdr.Flags()&header.IPv4FlagMoreFragments != 0 || ipHdr.FragmentOffset() != 0 {
			continue
		}
		totalLen := int(ipHdr.TotalLength())
		ipHdr = header.IPv4(raw[:totalLen])
		payload := ipHdr.Payload()
		if len(payload) < header.ICMPv4MinimumSize {
			continue
		}
		icmpHdr := header.ICMPv4(payload)
		if icmpHdr.Type() != header.ICMPv4Echo || icmpHdr.Code() != 0 {
			continue
		}
		nodeID, ok := p.resolve(ipHdr.DestinationAddr())
		if !ok || nodeID == "" {
			continue
		}
		pktCopy := make([]byte, totalLen)
		copy(pktCopy, raw[:totalLen])
		select {
		case p.sem <- struct{}{}:
		default:
			continue
		}
		go func(targetID string, packet []byte) {
			defer func() { <-p.sem }()
			p.handleEcho(targetID, packet)
		}(nodeID, pktCopy)
	}
	return nil
}

func (p *icmpPort) handleEcho(nodeID string, requestPacket []byte) {
	ctx, cancel := context.WithTimeout(p.ctx, defaultPingTimeout)
	defer cancel()
	if err := p.pinger.PingNode(ctx, nodeID); err != nil {
		return
	}
	ret := p.currentReturn()
	if ret == nil {
		return
	}
	reply := buildICMPEchoReply(requestPacket, ret.ReturnHeadroom())
	if reply == nil {
		return
	}
	ret.ReturnPackets([][]byte{reply})
}

func buildICMPEchoReply(requestPacket []byte, headroom int) []byte {
	if len(requestPacket) < header.IPv4MinimumSize {
		return nil
	}
	if headroom < 0 {
		headroom = 0
	}
	reply := make([]byte, headroom+len(requestPacket))
	copy(reply[headroom:], requestPacket)
	ipHdr := header.IPv4(reply[headroom:])
	icmpHdr := header.ICMPv4(ipHdr.Payload())
	if len(icmpHdr) < header.ICMPv4MinimumSize {
		return nil
	}
	src := ipHdr.SourceAddr()
	dst := ipHdr.DestinationAddr()
	ipHdr.SetSourceAddr(dst)
	ipHdr.SetDestinationAddr(src)
	ipHdr.SetTTL(defaultICMPReplyTTL)
	icmpHdr.SetType(header.ICMPv4EchoReply)
	icmpHdr.SetChecksum(0)
	icmpHdr.SetChecksum(header.ICMPv4Checksum(icmpHdr, 0))
	ipHdr.SetChecksum(0)
	ipHdr.SetChecksum(^ipHdr.CalculateChecksum())
	return reply
}
