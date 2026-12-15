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

	"portrait/internal/topology"
	"portrait/internal/tunhelper"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/logger"
)

const (
	defaultMTU        = 1500
	defaultUDPTimeout = 60 * time.Second
)

// Prefix is the default mesh IPv4 address range.
var Prefix = netip.MustParsePrefix(topology.DefaultMeshCIDR)

// AddrForNode deterministically maps a node id to an address inside Prefix.
func AddrForNode(nodeID string) netip.Addr {
	return AddrForNodeInPrefix(nodeID, Prefix)
}

// AddrForNodeInPrefix deterministically maps a node id to a usable host
// address inside prefix. The host address is chosen so that both addr and
// addr.Next() remain inside prefix (not network or broadcast), which sing-tun's
// system stack requires.
func AddrForNodeInPrefix(nodeID string, prefix netip.Prefix) netip.Addr {
	if !prefix.IsValid() || !prefix.Addr().Is4() || prefix.Bits() >= 30 {
		prefix = Prefix
	}
	prefix = prefix.Masked()
	sum := sha256.Sum256([]byte(nodeID))
	hostBits := 32 - prefix.Bits()
	hostMask := uint32(1<<hostBits) - 1
	host := binary.BigEndian.Uint32(sum[:4]) & hostMask
	if host == 0 {
		host = 1
	}
	if hostMask >= 3 && host >= hostMask-1 {
		host = hostMask - 2
	} else if host == hostMask {
		host--
	}
	base := prefix.Addr().As4()
	value := binary.BigEndian.Uint32(base[:]) | host
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], value)
	return netip.AddrFrom4(raw)
}

// Dialer connects to a node in the mesh.
type Dialer interface {
	DialNode(ctx context.Context, nodeID string, via []string, network, address string) (net.Conn, error)
}

// Pinger checks end-to-end mesh reachability to a node for ICMP echo replies.
type Pinger interface {
	PingNode(ctx context.Context, nodeID string) error
}

// Resolver maps a mesh IP to a node id.
type Resolver func(addr netip.Addr) (nodeID string, ok bool)

// Options configures a mesh TUN device.
type Options struct {
	// Open supplies an OS-managed mobile VPN packet channel. When set, no
	// privileged helper, interface monitor or desktop route setup is used.
	Open     OpenFunc
	Name     string
	Prefix   netip.Prefix
	SelfAddr netip.Addr
	MTU      uint32
	Dialer   Dialer
	Pinger   Pinger
	Resolve  Resolver
}

// Device is a running mesh TUN interface.
type Device struct {
	external  bool
	name      string
	prefix    netip.Prefix
	selfAddr  netip.Addr
	tun       tun.Tun
	helper    *tunhelper.Session
	health    *tunHealth
	stack     tun.Stack
	netMon    tun.NetworkUpdateMonitor
	ifMon     tun.DefaultInterfaceMonitor
	icmpPort  *icmpPort
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error
}

// Start creates the TUN interface and starts the packet stack.
func Start(opts Options) (*Device, error) {
	prefix := opts.Prefix
	if !prefix.IsValid() {
		prefix = Prefix
	}
	if !prefix.Addr().Is4() {
		return nil, errors.New("meshtun: Prefix must be a valid IPv4 prefix")
	}
	prefix = prefix.Masked()
	self := opts.SelfAddr.Unmap()
	if !self.IsValid() || !self.Is4() {
		return nil, errors.New("meshtun: SelfAddr must be a valid IPv4 address")
	}
	if !prefix.Contains(self) {
		return nil, fmt.Errorf("meshtun: SelfAddr %s is outside %s", self, prefix)
	}
	mtu := opts.MTU
	if mtu == 0 {
		mtu = defaultMTU
	}
	if opts.Open != nil {
		return startExternal(opts, prefix, self, mtu)
	}
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return nil, errors.New("meshtun: system VPN permission and packet channel required")
	}
	name := interfaceName(opts.Name)
	health := &tunHealth{}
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
	// On Linux, assigning self/bits to the TUN device lets the kernel install
	// the connected subnet route directly in the main table without adding
	// iproute2 policy rules that could collide with proxy TUNs (e.g. Clash).
	autoRoute := runtime.GOOS != "linux"
	var routeAddresses []netip.Prefix
	if autoRoute {
		routeAddresses = []netip.Prefix{prefix}
	}
	tunOptions := tun.Options{
		Name:                 name,
		Inet4Address:         []netip.Prefix{netip.PrefixFrom(self, prefix.Bits())},
		MTU:                  mtu,
		AutoRoute:            autoRoute,
		Inet4RouteAddress:    routeAddresses,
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

	var (
		native        tun.Tun
		helperSession *tunhelper.Session
	)
	if !HasDirectPrivilege() && tunhelper.Running() {
		sess, hErr := tunhelper.Open(ctx, tunhelper.OpenRequest{
			Name:     name,
			Prefix:   prefix,
			SelfAddr: self,
			MTU:      mtu,
		})
		if hErr != nil {
			cancel()
			_ = interfaceMonitor.Close()
			_ = networkMonitor.Close()
			return nil, fmt.Errorf("meshtun: open TUN via helper: %w", hErr)
		}
		helperSession = sess
		tunOptions.Name = sess.Device
		tunOptions.AutoRoute = false
		tunOptions.Inet4RouteAddress = nil
		tunOptions.EXP_ExternalConfiguration = true
		if sess.HasFD() {
			tunOptions.FileDescriptor = sess.TakeFD()
			native, err = tun.New(tunOptions)
		} else if sess.Stream != nil {
			native = newStreamTUN(sess.Device, sess.Stream, health)
			err = nil
		} else {
			err = errors.New("tunhelper returned session without FD or packet stream")
		}
		if err != nil {
			cancel()
			_ = helperSession.Close()
			_ = interfaceMonitor.Close()
			_ = networkMonitor.Close()
			return nil, fmt.Errorf("meshtun: attach helper TUN %q: %w", sess.Device, err)
		}
		interfaceMonitor.RegisterMyInterface(sess.Device)
	} else {
		native, err = tun.New(tunOptions)
		if err != nil {
			cancel()
			_ = interfaceMonitor.Close()
			_ = networkMonitor.Close()
			return nil, fmt.Errorf("meshtun: create TUN %q (root or administrator privileges may be required): %w", name, err)
		}
	}
	var icmp *icmpPort
	if opts.Pinger != nil {
		icmp = newICMPPort(ctx, self, mtu, opts.Pinger, opts.Resolve)
	}
	handler := NewHandlerWithPrefix(prefix, self, opts.Dialer, opts.Resolve, icmp)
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
		_ = helperSession.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: create %s stack: %w", stackName, err)
	}
	if err = native.Start(); err != nil {
		cancel()
		_ = stack.Close()
		_ = native.Close()
		_ = helperSession.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: start TUN routing for %q: %w", name, err)
	}
	if err = stack.Start(); err != nil {
		cancel()
		_ = stack.Close()
		_ = native.Close()
		_ = helperSession.Close()
		_ = interfaceMonitor.Close()
		_ = networkMonitor.Close()
		return nil, fmt.Errorf("meshtun: start %s stack: %w", stackName, err)
	}
	actualName := name
	if helperSession != nil && helperSession.Device != "" {
		actualName = helperSession.Device
	}
	if resolvedName, nameErr := native.Name(); nameErr == nil && resolvedName != "" {
		actualName = resolvedName
	}
	return &Device{
		name:     actualName,
		prefix:   prefix,
		selfAddr: self,
		tun:      native,
		helper:   helperSession,
		health:   health,
		stack:    stack,
		netMon:   networkMonitor,
		ifMon:    interfaceMonitor,
		icmpPort: icmp,
		cancel:   cancel,
	}, nil
}

// Name returns the TUN interface name.
func (d *Device) Name() string {
	if d == nil {
		return ""
	}
	return d.name
}

// Prefix returns the IPv4 subnet configured on this TUN interface.
func (d *Device) Prefix() netip.Prefix {
	if d == nil {
		return netip.Prefix{}
	}
	return d.prefix
}

// SelfAddr returns the local mesh IPv4 address configured on this TUN interface.
func (d *Device) SelfAddr() netip.Addr {
	if d == nil {
		return netip.Addr{}
	}
	return d.selfAddr
}

// Alive reports whether the device's packet stream is still usable.
func (d *Device) Alive() bool {
	return d != nil && d.health != nil && !d.health.dead.Load()
}

// Err reports the error that stopped the packet stream, if any.
func (d *Device) Err() error {
	if d == nil || d.health == nil {
		return nil
	}
	return d.health.err()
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
		// Native VPN queues may be blocked after suspension or revocation.
		// Unblock packet I/O before waiting for the protocol stack to stop.
		if d.external && d.tun != nil {
			closeErrors = append(closeErrors, d.tun.Close())
		}
		if d.icmpPort != nil {
			d.icmpPort.Close()
		}
		if d.stack != nil {
			closeErrors = append(closeErrors, d.stack.Close())
		}
		if d.tun != nil && !d.external {
			closeErrors = append(closeErrors, d.tun.Close())
		}
		if d.helper != nil {
			closeErrors = append(closeErrors, d.helper.Close())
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
