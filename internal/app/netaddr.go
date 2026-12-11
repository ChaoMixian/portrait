package app

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

// DetectAutoAddrs returns host:port strings for every non-loopback unicast
// IPv4/IPv6 address on the local machine.
func DetectAutoAddrs(meshPort int) []string {
	if meshPort <= 0 {
		meshPort = DefaultMeshPort
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	addrs := make([]string, 0)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifaceAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range ifaceAddrs {
			var ip net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			default:
				continue
			}
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
				continue
			}
			host := ip.String()
			if host == "" {
				continue
			}
			hostPort := net.JoinHostPort(host, strconv.Itoa(meshPort))
			if _, ok := seen[hostPort]; ok {
				continue
			}
			seen[hostPort] = struct{}{}
			addrs = append(addrs, hostPort)
		}
	}
	sort.Strings(addrs)
	return addrs
}

// MeshAutoAddrs returns addresses that match the mesh listener's address
// family. A loopback-only listener must not advertise LAN or public addresses
// that no peer can reach.
func MeshAutoAddrs(listenAddr string, meshPort int) []string {
	if meshPort <= 0 {
		meshPort = DefaultMeshPort
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		return DetectAutoAddrs(meshPort)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return DetectAutoAddrs(meshPort)
	}
	if ip.IsLoopback() {
		return nil
	}
	if !ip.IsUnspecified() {
		return []string{net.JoinHostPort(ip.String(), strconv.Itoa(meshPort))}
	}
	// The mesh UDP socket is IPv4-first. Treat a wildcard listener as IPv4
	// unless the host has no usable IPv4 address, so an IPv6-only invite token
	// cannot be produced by a dual-stack wildcard bind.
	wantIPv4 := true
	all := DetectAutoAddrs(meshPort)
	out := make([]string, 0, len(all))
	for _, addr := range all {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			continue
		}
		candidate := net.ParseIP(host)
		if candidate == nil || (candidate.To4() != nil) != wantIPv4 {
			continue
		}
		out = append(out, addr)
	}
	if len(out) == 0 && ip.To4() == nil {
		// Honour an explicitly requested IPv6 wildcard when there is no
		// usable IPv4 interface.
		for _, addr := range all {
			host, _, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				continue
			}
			candidate := net.ParseIP(host)
			if candidate == nil || candidate.To4() != nil {
				continue
			}
			out = append(out, addr)
		}
	}
	return out
}

// EnsurePort appends a port to host or IP strings that do not already have
// one. Existing host:port values (including bracketed IPv6) are returned
// unchanged.
func EnsurePort(addr string, port int) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if host, rawPort, err := net.SplitHostPort(addr); err == nil && host != "" && rawPort != "" {
		return addr
	}
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		host := strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]")
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	if ip := net.ParseIP(addr); ip != nil {
		return net.JoinHostPort(addr, strconv.Itoa(port))
	}
	if strings.HasSuffix(addr, ":") {
		return addr + strconv.Itoa(port)
	}
	if strings.Contains(addr, ":") {
		// Looks like an already qualified (but malformed) address. Preserve it
		// rather than producing a nonsensical second port.
		return addr
	}
	return net.JoinHostPort(addr, strconv.Itoa(port))
}

// AddrPort extracts the port from a listen address, falling back to fallback
// when the address is a bare host/IP or otherwise unparseable.
func AddrPort(addr string, fallback int) int {
	if _, rawPort, err := net.SplitHostPort(addr); err == nil {
		if port, convErr := strconv.Atoi(rawPort); convErr == nil && port > 0 {
			return port
		}
	}
	return fallback
}
