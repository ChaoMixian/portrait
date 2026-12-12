package transport

import (
	"net"
	"sort"
)

// Uplink pinning.
//
// Proxy clients in TUN mode (Clash, sing-box, Surge...) and full-tunnel VPNs
// take over routing for public addresses. Mesh UDP sent through them is
// proxied or dropped, so no peer can be reached. When the route to the
// internet leaves through such a virtual interface, the mesh socket is pinned
// to the physical uplink instead, the same way sing-box's
// auto_detect_interface and Tailscale's netns avoid routing loops.

// uplinkProbe is a public address used only to ask the OS which source
// address it would pick; no packet is sent.
var uplinkProbe = &net.UDPAddr{IP: net.IPv4(1, 1, 1, 1), Port: 53}

// routeHijacked reports whether traffic to the internet currently leaves
// through a virtual (point-to-point or excluded-range) interface.
func routeHijacked() bool {
	conn, err := net.DialUDP("udp4", nil, uplinkProbe)
	if err != nil {
		return false
	}
	src := conn.LocalAddr().(*net.UDPAddr).IP
	_ = conn.Close()
	if isIgnoredInterfaceIP(src) {
		return true
	}
	iface := interfaceWithIP(src)
	return iface != nil && iface.Flags&net.FlagPointToPoint != 0
}

func interfaceWithIP(ip net.IP) *net.Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for i := range ifaces {
		addrs, _ := ifaces[i].Addrs()
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
				return &ifaces[i]
			}
		}
	}
	return nil
}

// physicalUplink is a usable, non-virtual interface carrying an IPv4 address.
func physicalUplink(iface net.Interface) bool {
	if iface.Flags&net.FlagUp == 0 || iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return false
	}
	addrs, _ := iface.Addrs()
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !isIgnoredInterfaceIP(ip4) {
			return true
		}
	}
	return false
}

// pickUplink returns the interface the mesh should pin to, or nil when the
// normal route already reaches the internet directly. Interfaces holding a
// default route are preferred, in the order defaultRouteInterfaces reports.
func pickUplink() *net.Interface {
	if !routeHijacked() {
		return nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	byIndex := make(map[int]net.Interface, len(ifaces))
	for _, iface := range ifaces {
		if physicalUplink(iface) {
			byIndex[iface.Index] = iface
		}
	}
	for _, index := range defaultRouteInterfaces() {
		if iface, ok := byIndex[index]; ok {
			return &iface
		}
	}
	candidates := make([]net.Interface, 0, len(byIndex))
	for _, iface := range byIndex {
		candidates = append(candidates, iface)
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Index < candidates[j].Index })
	return &candidates[0]
}

// pinUplink re-evaluates routing and pins (or unpins) the mesh socket. It
// returns the interface name now in use, "" when unpinned.
func (s *Service) pinUplink(conn *net.UDPConn) string {
	if conn == nil || !uplinkSupported {
		return ""
	}
	// A socket bound to a specific address (loopback in tests, a chosen
	// interface in production) already picked its path; never override it.
	if local, ok := conn.LocalAddr().(*net.UDPAddr); ok && !local.IP.IsUnspecified() {
		return ""
	}
	iface := pickUplink()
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
	if err := bindToInterface(conn, index); err != nil {
		return ""
	}
	s.netMu.Lock()
	s.uplinkIndex = index
	s.natInfo.Uplink = name
	s.netMu.Unlock()
	return name
}
