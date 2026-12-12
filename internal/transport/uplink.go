package transport

import (
	"errors"
	"net"
	"net/netip"
	"sort"

	"github.com/sagernet/sing/common/control"
)

// Uplink pinning.
//
// Proxy clients in TUN mode (Clash, sing-box, Surge...) and full-tunnel VPNs
// take over routing for public addresses. Mesh UDP sent through them is
// proxied or dropped, so no peer can be reached. When the route to the
// internet leaves through such a virtual interface, the mesh socket is pinned
// to the physical default interface detected by sing-tun's
// DefaultInterfaceMonitor via sing's cross-platform control.BindToInterface
// (IP_BOUND_IF on macOS, SO_BINDTOIFINDEX/SO_BINDTODEVICE on Linux,
// IP_UNICAST_IF/IPV6_UNICAST_IF on Windows).

// uplinkProbe is a public address used only to ask the OS which source
// address it would pick; no packet is sent.
var uplinkProbe = &net.UDPAddr{IP: net.IPv4(1, 1, 1, 1), Port: 53}

func (s *Service) defaultInterface() (*control.Interface, control.InterfaceFinder) {
	s.roamMu.Lock()
	monitor := s.ifMonitor
	finder := s.ifFinder
	s.roamMu.Unlock()
	var def *control.Interface
	if monitor != nil {
		def = monitor.DefaultInterface()
	}
	if finder == nil {
		finder = control.NewDefaultInterfaceFinder()
		_ = finder.Update()
	}
	return def, finder
}

// routeHijacked reports whether traffic to the internet currently leaves
// through a virtual/proxy interface instead of the system's physical uplink.
func routeHijacked(def *control.Interface, finder control.InterfaceFinder) bool {
	conn, err := net.DialUDP("udp4", nil, uplinkProbe)
	if err != nil {
		return false
	}
	src := conn.LocalAddr().(*net.UDPAddr).IP
	_ = conn.Close()
	if isIgnoredInterfaceIP(src) {
		return true
	}
	addr, ok := netip.AddrFromSlice(src)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	routeIface, err := finder.ByAddr(addr)
	if err != nil {
		_ = finder.Update()
		routeIface, _ = finder.ByAddr(addr)
	}
	if routeIface == nil {
		return false
	}
	if routeIface.Flags&net.FlagPointToPoint != 0 {
		return true
	}
	// On Linux (policy routing tables) and Windows (Wintun adapters without
	// FlagPointToPoint), a proxy TUN steers public traffic away from the
	// physical default route reported by DefaultInterfaceMonitor.
	return def != nil && routeIface.Index != def.Index
}

// isPhysicalInterface reports whether iface is a usable, non-virtual interface
// carrying a non-excluded IPv4 address.
func isPhysicalInterface(iface *control.Interface) bool {
	if iface == nil || iface.Flags&net.FlagUp == 0 || iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return false
	}
	for _, prefix := range iface.Addresses {
		addr := prefix.Addr().Unmap()
		if !addr.Is4() {
			continue
		}
		ip4 := net.IP(addr.AsSlice())
		if !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !isIgnoredInterfaceIP(ip4) {
			return true
		}
	}
	return false
}

// pickUplink returns the interface the mesh should pin to, or nil when the
// normal route already reaches the internet directly.
func (s *Service) pickUplink() (*control.Interface, control.InterfaceFinder) {
	def, finder := s.defaultInterface()
	if !routeHijacked(def, finder) {
		return nil, finder
	}
	if isPhysicalInterface(def) {
		return def, finder
	}
	ifaces := finder.Interfaces()
	if len(ifaces) == 0 {
		_ = finder.Update()
		ifaces = finder.Interfaces()
	}
	candidates := make([]control.Interface, 0, len(ifaces))
	for i := range ifaces {
		if isPhysicalInterface(&ifaces[i]) {
			candidates = append(candidates, ifaces[i])
		}
	}
	if len(candidates) == 0 {
		return nil, finder
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Index < candidates[j].Index })
	return &candidates[0], finder
}

func applyUplinkBind(conn *net.UDPConn, finder control.InterfaceFinder, iface *control.Interface) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var bind control.Func
	if iface != nil {
		bind = control.BindToInterface(finder, iface.Name, iface.Index)
	} else {
		bind = control.UnbindFromInterface()
	}
	local, _ := conn.LocalAddr().(*net.UDPAddr)
	if local != nil && local.IP != nil && local.IP.To4() != nil {
		return bind("udp4", "", raw)
	}
	// Dual-stack socket (e.g. [::]:17071): bind both families so macOS sets
	// IP_BOUND_IF and IPV6_BOUND_IF, while Linux and Windows bind the socket.
	err4 := bind("udp4", "", raw)
	err6 := bind("udp6", "", raw)
	if err4 != nil && err6 != nil {
		return errors.Join(err4, err6)
	}
	return nil
}

// pinUplink re-evaluates routing and pins (or unpins) the mesh socket. It
// returns the interface name now in use, "" when unpinned.
func (s *Service) pinUplink(conn *net.UDPConn) string {
	if conn == nil {
		return ""
	}
	// A socket bound to a specific address (loopback in tests, a chosen
	// interface in production) already picked its path; never override it.
	if local, ok := conn.LocalAddr().(*net.UDPAddr); ok && !local.IP.IsUnspecified() {
		return ""
	}
	iface, finder := s.pickUplink()
	index, name := 0, ""
	if iface != nil {
		index, name = iface.Index, iface.Name
	}
	s.netMu.Lock()
	same := s.uplinkIndex == index
	s.netMu.Unlock()
	if same {
		return name
	}
	if err := applyUplinkBind(conn, finder, iface); err != nil {
		return ""
	}
	s.netMu.Lock()
	s.uplinkIndex = index
	s.natInfo.Uplink = name
	s.netMu.Unlock()
	return name
}
