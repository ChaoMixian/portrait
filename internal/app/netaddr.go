package app

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

// UIListenOff disables the TCP WebUI listener while keeping the local Unix
// socket available for the CLI and desktop shell.
const UIListenOff = "off"

// UIListenerDisabled reports whether addr disables the TCP WebUI listener.
func UIListenerDisabled(addr string) bool {
	return strings.EqualFold(strings.TrimSpace(addr), UIListenOff)
}

// NormalizeUIListenAddr validates a WebUI listen address or the "off" marker.
func NormalizeUIListenAddr(raw string) (string, error) {
	if UIListenerDisabled(raw) {
		return UIListenOff, nil
	}
	return NormalizeListenAddr(raw)
}

// NormalizeListenAddr validates and canonicalizes a host:port listen address.
// Port 0 is allowed and asks the operating system to choose a free port.
func NormalizeListenAddr(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("listen address is required")
	}
	host, rawPort, err := net.SplitHostPort(raw)
	if err != nil {
		return "", fmt.Errorf("listen address must be host:port: %w", err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 0 || port > 65535 {
		return "", errors.New("listen port must be between 0 and 65535")
	}
	return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)), nil
}

// NormalizeAdvertise validates public mesh addresses and appends the mesh
// port to bare hosts. Unspecified addresses are rejected; loopback is allowed
// only when the mesh listener itself is loopback (useful for local testing).
func NormalizeAdvertise(addrs []string, meshAddr string) ([]string, error) {
	meshHost, meshRawPort, meshAddrErr := net.SplitHostPort(meshAddr)
	meshPort := 0
	if meshAddrErr == nil {
		meshPort, _ = strconv.Atoi(meshRawPort)
	}
	allowLoopback := strings.EqualFold(meshHost, "localhost")
	if ip := net.ParseIP(meshHost); ip != nil {
		allowLoopback = ip.IsLoopback()
	}
	out := make([]string, 0, len(addrs))
	seen := make(map[string]struct{}, len(addrs))
	for _, raw := range addrs {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == '\t' || r == ' '
		}) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if meshPort == 0 && !hasExplicitPort(part) {
				return nil, fmt.Errorf("public address %q must include a port when the mesh port is 0", part)
			}
			ensured := EnsurePort(part, meshPort)
			host, rawPort, err := net.SplitHostPort(ensured)
			if err != nil || strings.TrimSpace(host) == "" {
				return nil, fmt.Errorf("public address %q must be host or host:port", part)
			}
			port, err := strconv.Atoi(rawPort)
			if err != nil || port <= 0 || port > 65535 {
				return nil, fmt.Errorf("public address %q has an invalid port", part)
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
				return nil, fmt.Errorf("public address %q is not reachable by peers", part)
			}
			if !allowLoopback {
				if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost") {
					return nil, fmt.Errorf("public address %q is not reachable by peers", part)
				}
			}
			canonical := net.JoinHostPort(host, strconv.Itoa(port))
			if _, exists := seen[canonical]; exists {
				continue
			}
			seen[canonical] = struct{}{}
			out = append(out, canonical)
		}
	}
	return out, nil
}

func hasExplicitPort(addr string) bool {
	_, rawPort, err := net.SplitHostPort(addr)
	return err == nil && rawPort != ""
}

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
