package meshtun

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/logger"
)

const (
	defaultMTU        = 1500
	defaultUDPTimeout = 60 * time.Second
)

// Prefix is the mesh IPv4 address range.
var Prefix = netip.MustParsePrefix("100.64.0.0/10")

// AddrForNode deterministically maps a node id to an address inside Prefix.
func AddrForNode(nodeID string) netip.Addr {
	sum := sha256.Sum256([]byte(nodeID))
	hostBits := 32 - Prefix.Bits()
	hostMask := uint32(1<<hostBits) - 1
	host := binary.BigEndian.Uint32(sum[:4]) & hostMask
	if host == 0 {
		host = 1
	}
	if host == hostMask {
		host--
	}
	base := Prefix.Masked().Addr().As4()
	value := binary.BigEndian.Uint32(base[:]) | host
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], value)
	return netip.AddrFrom4(raw)
}

// Dialer connects to a node in the mesh.
type Dialer interface {
	DialNode(ctx context.Context, nodeID string, via []string, network, address string) (net.Conn, error)
}

// Resolver maps a mesh IP to a node id.
type Resolver func(addr netip.Addr) (nodeID string, ok bool)

// Options configures a mesh TUN device.
type Options struct {
	Name     string
	SelfAddr netip.Addr
	MTU      uint32
	Dialer   Dialer
	Resolve  Resolver
}

// Device is a running mesh TUN interface.
type Device struct {
	name      string
	tun       tun.Tun
	stack     tun.Stack
	netMon    tun.NetworkUpdateMonitor
	ifMon     tun.DefaultInterfaceMonitor
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error
}

// Start creates the TUN interface and starts the packet stack.
func Start(opts Options) (*Device, error) {
	self := opts.SelfAddr.Unmap()
	if !self.IsValid() || !self.Is4() {
		return nil, errors.New("meshtun: SelfAddr must be a valid IPv4 address")
	}
	if !Prefix.Contains(self) {
		return nil, fmt.Errorf("meshtun: SelfAddr %s is outside %s", self, Prefix)
	}
	mtu := opts.MTU
	if mtu == 0 {
		mtu = defaultMTU
	}
	name := interfaceName(opts.Name)
	ctx, cancel := context.WithCancel(context.Background())
	networkMonitor, err := tun.NewNetworkUpdateMonitor(logger.NOP())
	if err != nil {
		cancel()
		return nil, fmt.Errorf("meshtun: create network monitor: %w", err)
	}
	interfaceFinder := control.NewDefaultInterfaceFinder()
	interfaceMonitor, err := tun.NewDefaultInterfaceMonitor(networkMonitor, logger.NOP(), tun.DefaultInterfaceMonitorOptions{
		InterfaceFinder: interfaceFinder,
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("meshtun: create interface monitor: %w", err)
	}
	tunOptions := tun.Options{
		Name:                 name,
		Inet4Address:         []netip.Prefix{netip.PrefixFrom(self, Prefix.Bits())},
		MTU:                  mtu,
		AutoRoute:            true,
		Inet4RouteAddress:    []netip.Prefix{Prefix},
		DNSMode:              tun.DNSModeDisabled,
		EXP_DisableDNSHijack: true,
		StrictRoute:          false,
		InterfaceFinder:      interfaceFinder,
		InterfaceMonitor:     interfaceMonitor,
	}
	if err = networkMonitor.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("meshtun: start network monitor: %w", err)
	}
	if err = interfaceMonitor.Start(); err != nil {
		cancel()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: start interface monitor: %w", err)
	}
	native, err := tun.New(tunOptions)
	if err != nil {
		cancel()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: create TUN %q (root or administrator privileges may be required): %w", name, err)
	}
	handler := NewHandler(self, opts.Dialer, opts.Resolve)
	stackName := "system"
	if tun.WithGVisor {
		stackName = "mixed"
	}
	stack, err := tun.NewStack(stackName, tun.StackOptions{
		Context:     ctx,
		Tun:         native,
		TunOptions:  tunOptions,
		UDPTimeout:  defaultUDPTimeout,
		ICMPTimeout: defaultUDPTimeout,
		UDPMapping:  tun.NATMappingAddressAndPortDependent,
		Handler:     handler,
		Logger:      logger.NOP(),
	})
	if err != nil {
		cancel()
		_ = native.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: create %s stack: %w", stackName, err)
	}
	if err = native.Start(); err != nil {
		cancel()
		_ = stack.Close()
		_ = native.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: start TUN routing for %q: %w", name, err)
	}
	if err = stack.Start(); err != nil {
		cancel()
		_ = stack.Close()
		_ = native.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: start %s stack: %w", stackName, err)
	}
	actualName := name
	if resolvedName, nameErr := native.Name(); nameErr == nil && resolvedName != "" {
		actualName = resolvedName
	}
	return &Device{
		name:   actualName,
		tun:    native,
		stack:  stack,
		netMon: networkMonitor,
		ifMon:  interfaceMonitor,
		cancel: cancel,
	}, nil
}

// Name returns the TUN interface name.
func (d *Device) Name() string {
	if d == nil {
		return ""
	}
	return d.name
}

// Close stops the stack and closes the TUN interface.
func (d *Device) Close() error {
	if d == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		if d.cancel != nil {
			d.cancel()
		}
		var closeErrors []error
		if d.stack != nil {
			closeErrors = append(closeErrors, d.stack.Close())
		}
		if d.tun != nil {
			closeErrors = append(closeErrors, d.tun.Close())
		}
		if d.ifMon != nil {
			closeErrors = append(closeErrors, d.ifMon.Close())
		}
		if d.netMon != nil {
			closeErrors = append(closeErrors, d.netMon.Close())
		}
		d.closeErr = errors.Join(closeErrors...)
	})
	return d.closeErr
}

func interfaceName(name string) string {
	if name != "" {
		if runtime.GOOS == "darwin" && name == "utun" {
			return darwinInterfaceName()
		}
		return name
	}
	switch runtime.GOOS {
	case "darwin":
		return darwinInterfaceName()
	case "windows":
		return "Portrait"
	default:
		return "portrait0"
	}
}

func darwinInterfaceName() string {
	name := tun.CalculateInterfaceName("utun")
	if name == "" || name == "utun" {
		return "utun0"
	}
	return name
}

func localAddress(port uint16) string {
	return net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
}
