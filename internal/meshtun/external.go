package meshtun

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"sync"

	tun "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/logger"
)

// InterfaceConfig is the complete split-tunnel configuration for a native VPN.
// Only Prefix is routed; the application's transport must remain outside it.
type InterfaceConfig struct {
	Address netip.Addr
	Prefix  netip.Prefix
	MTU     uint32
}

// OpenFunc applies the native VPN configuration and returns raw IP packets.
// Each Read/Write transfers exactly one packet, without a utun family header.
// Close must unblock pending reads and writes and release the native tunnel.
type OpenFunc func(InterfaceConfig) (io.ReadWriteCloser, error)

type externalTUN struct {
	io.ReadWriteCloser
	health        *tunHealth
	once          sync.Once
	err           error
	mtu           uint32
	closeEndpoint func()
}

func (*externalTUN) Name() (string, error)                { return "portrait-vpn", nil }
func (*externalTUN) Start() error                         { return nil }
func (*externalTUN) UpdateRouteOptions(tun.Options) error { return nil }
func (t *externalTUN) Read(p []byte) (int, error) {
	n, err := t.ReadWriteCloser.Read(p)
	t.health.fail(err)
	return n, err
}
func (t *externalTUN) Write(p []byte) (int, error) {
	n, err := t.ReadWriteCloser.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	t.health.fail(err)
	return n, err
}
func (t *externalTUN) Close() error {
	t.once.Do(func() {
		t.err = t.ReadWriteCloser.Close()
		if t.closeEndpoint != nil {
			t.closeEndpoint()
		}
	})
	return t.err
}

func startExternal(opts Options, prefix netip.Prefix, self netip.Addr, mtu uint32) (*Device, error) {
	if !tun.WithGVisor {
		return nil, errors.New("meshtun: native VPN requires the with_gvisor build tag")
	}
	if mtu < 576 || mtu > 65535 {
		return nil, errors.New("meshtun: invalid VPN MTU")
	}
	packets, err := opts.Open(InterfaceConfig{Address: self, Prefix: prefix, MTU: mtu})
	if err != nil {
		return nil, err
	}
	if packets == nil {
		return nil, errors.New("meshtun: native VPN returned no packet channel")
	}
	health := &tunHealth{}
	native := &externalTUN{ReadWriteCloser: packets, health: health, mtu: mtu}
	ctx, cancel := context.WithCancel(context.Background())
	var icmp *icmpPort
	if opts.Pinger != nil {
		icmp = newICMPPort(ctx, self, mtu, opts.Pinger, opts.Resolve)
	}
	device := &Device{external: true, name: "portrait-vpn", prefix: prefix, selfAddr: self, tun: native, health: health, cancel: cancel, icmpPort: icmp}
	stack, err := tun.NewStack("gvisor", tun.StackOptions{
		Context: ctx, Tun: native,
		TunOptions: tun.Options{MTU: mtu, Inet4Address: []netip.Prefix{netip.PrefixFrom(self, prefix.Bits())}, DNSMode: tun.DNSModeDisabled, EXP_DisableDNSHijack: true, EXP_ExternalConfiguration: true},
		UDPTimeout: defaultUDPTimeout, ICMPTimeout: defaultUDPTimeout,
		UDPMapping: tun.NATMappingAddressAndPortDependent,
		Handler:    NewHandlerWithPrefix(prefix, self, opts.Dialer, opts.Resolve, icmp), Logger: logger.NOP(),
	})
	if err != nil {
		_ = device.Close()
		return nil, err
	}
	device.stack = stack
	if err = stack.Start(); err != nil {
		_ = device.Close()
		return nil, err
	}
	return device, nil
}
