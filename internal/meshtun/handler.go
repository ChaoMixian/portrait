package meshtun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing-tun/gtcpip/header"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

// Handler terminates TUN flows and forwards them to mesh nodes.
type Handler struct {
	prefix     netip.Prefix
	self       netip.Addr
	dialer     Dialer
	resolve    Resolver
	icmpPort   *icmpPort
	udpTimeout time.Duration
}

// NewHandler creates a TUN flow handler for the default mesh prefix.
func NewHandler(self netip.Addr, dialer Dialer, resolve Resolver) *Handler {
	return NewHandlerWithPrefix(Prefix, self, dialer, resolve, nil)
}

// NewHandlerWithPrefix creates a TUN flow handler scoped to prefix.
func NewHandlerWithPrefix(prefix netip.Prefix, self netip.Addr, dialer Dialer, resolve Resolver, icmp *icmpPort) *Handler {
	if !prefix.IsValid() {
		prefix = Prefix
	}
	return &Handler{
		prefix:     prefix.Masked(),
		self:       self.Unmap(),
		dialer:     dialer,
		resolve:    resolve,
		icmpPort:   icmp,
		udpTimeout: defaultUDPTimeout,
	}
}

// JudgeFlow accepts mesh destinations and rejects or drops everything else.
func (h *Handler) JudgeFlow(network uint8, source netip.AddrPort, destination netip.AddrPort, firstPacket []byte) tun.FlowVerdict {
	destinationAddr := destination.Addr().Unmap()
	if !destinationAddr.IsValid() || !h.prefix.Contains(destinationAddr) {
		return tun.FlowVerdict{Action: tun.ActionReject}
	}
	if network == uint8(header.ICMPv4ProtocolNumber) && destinationAddr != h.self {
		if h.icmpPort != nil {
			return tun.FlowVerdict{Action: tun.ActionFlow, Port: h.icmpPort}
		}
		return tun.FlowVerdict{Action: tun.ActionDrop}
	}
	if network == uint8(header.ICMPv6ProtocolNumber) && destinationAddr != h.self {
		return tun.FlowVerdict{Action: tun.ActionDrop}
	}
	return tun.FlowVerdict{Action: tun.ActionAccept}
}

// NewDNSPacket drops DNS packets until MagicDNS is implemented.
func (h *Handler) NewDNSPacket(payload []byte, source M.Socksaddr, destination M.Socksaddr, writer N.PacketWriter) {
}

// NewConnectionEx proxies a TCP connection to its mesh destination.
func (h *Handler) NewConnectionEx(ctx context.Context, conn net.Conn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote, err := h.dial(ctx, destination, "tcp")
	if err != nil {
		_ = conn.Close()
		callOnClose(onClose, err)
		return
	}
	err = proxyTCP(ctx, conn, remote)
	callOnClose(onClose, err)
}

// NewPacketConnectionEx proxies a UDP flow to its mesh destination.
func (h *Handler) NewPacketConnectionEx(ctx context.Context, conn N.PacketConn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote, err := h.dial(ctx, destination, "udp")
	if err != nil {
		_ = conn.Close()
		callOnClose(onClose, err)
		return
	}
	err = h.copyUDP(ctx, conn, remote, destination)
	callOnClose(onClose, err)
}

func (h *Handler) dial(ctx context.Context, destination M.Socksaddr, network string) (net.Conn, error) {
	destinationAddr := destination.Addr.Unmap()
	if !destinationAddr.IsValid() {
		return nil, fmt.Errorf("meshtun: invalid destination %s", destination)
	}
	address := localAddress(destination.Port)
	if destinationAddr == h.self {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, address)
	}
	if h.resolve == nil {
		return nil, fmt.Errorf("meshtun: no resolver for %s", destinationAddr)
	}
	nodeID, ok := h.resolve(destinationAddr)
	if !ok || nodeID == "" {
		return nil, fmt.Errorf("meshtun: no node for mesh address %s", destinationAddr)
	}
	if h.dialer == nil {
		return nil, fmt.Errorf("meshtun: no dialer for node %s", nodeID)
	}
	return h.dialer.DialNode(ctx, nodeID, nil, network, address)
}

func proxyTCP(ctx context.Context, local net.Conn, remote net.Conn) error {
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = local.Close()
			_ = remote.Close()
		})
	}
	defer closeBoth()
	stopMonitor := make(chan struct{})
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		select {
		case <-ctx.Done():
			closeBoth()
		case <-stopMonitor:
		}
	}()
	defer func() {
		close(stopMonitor)
		<-monitorDone
	}()
	errorsCh := make(chan error, 2)
	go func() {
		errorsCh <- copyAndHalfClose(remote, local)
	}()
	go func() {
		errorsCh <- copyAndHalfClose(local, remote)
	}()
	firstErr := <-errorsCh
	if firstErr != nil {
		closeBoth()
	}
	secondErr := <-errorsCh
	if firstErr == nil && isClosedError(secondErr) {
		return nil
	}
	if secondErr == nil && isClosedError(firstErr) {
		return nil
	}
	if firstErr != nil {
		return firstErr
	}
	return secondErr
}

func copyAndHalfClose(destination net.Conn, source net.Conn) error {
	if _, err := io.Copy(destination, source); err != nil {
		return err
	}
	if canCloseWrite(destination) {
		err := N.CloseWrite(destination)
		if err != nil && !isClosedError(err) {
			return err
		}
		return nil
	}
	_ = destination.Close()
	return nil
}

func canCloseWrite(writer io.Writer) bool {
	writer, _ = N.UnwrapCountWriter(writer, nil)
	_, ok := N.UnwrapWriter(writer).(N.WriteCloser)
	return ok
}

func isClosedError(err error) bool {
	return err == nil || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

func (h *Handler) copyUDP(ctx context.Context, tunConn N.PacketConn, remote net.Conn, destination M.Socksaddr) error {
	timeout := h.udpTimeout
	if timeout <= 0 {
		timeout = defaultUDPTimeout
	}
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = tunConn.Close()
			_ = remote.Close()
		})
	}
	defer closeBoth()
	var idle atomic.Bool
	activity := make(chan struct{}, 1)
	done := make(chan struct{})
	supervisorDone := make(chan struct{})
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	go func() {
		defer close(supervisorDone)
		for {
			select {
			case <-activity:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(timeout)
			case <-timer.C:
				idle.Store(true)
				closeBoth()
				return
			case <-ctx.Done():
				closeBoth()
				return
			case <-done:
				return
			}
		}
	}()
	defer func() {
		close(done)
		<-supervisorDone
	}()
	errorsCh := make(chan error, 2)
	go func() {
		errorsCh <- copyTunToRemote(tunConn, remote, activity)
	}()
	go func() {
		errorsCh <- copyRemoteToTun(remote, tunConn, destination, activity)
	}()
	firstErr := <-errorsCh
	closeBoth()
	secondErr := <-errorsCh
	if idle.Load() {
		return nil
	}
	for _, err := range []error{firstErr, secondErr} {
		if err != nil && !isClosedError(err) {
			return err
		}
	}
	return nil
}

func copyTunToRemote(tunConn N.PacketConn, remote net.Conn, activity chan<- struct{}) error {
	for {
		packet := buf.NewPacket()
		if _, err := tunConn.ReadPacket(packet); err != nil {
			packet.Release()
			return err
		}
		packetLen := packet.Len()
		n, err := remote.Write(packet.Bytes())
		packet.Release()
		if err == nil && n != packetLen {
			err = io.ErrShortWrite
		}
		if err != nil {
			return err
		}
		signalActivity(activity)
	}
}

func copyRemoteToTun(remote net.Conn, tunConn N.PacketConn, destination M.Socksaddr, activity chan<- struct{}) error {
	data := make([]byte, 65535)
	for {
		n, err := remote.Read(data)
		if err != nil {
			return err
		}
		packet := buf.NewSize(n)
		_, _ = packet.Write(data[:n])
		if err = tunConn.WritePacket(packet, destination); err != nil {
			packet.Release()
			return err
		}
		signalActivity(activity)
	}
}

func signalActivity(activity chan<- struct{}) {
	select {
	case activity <- struct{}{}:
	default:
	}
}

func callOnClose(onClose N.CloseHandlerFunc, err error) {
	if onClose != nil {
		onClose(err)
	}
}
