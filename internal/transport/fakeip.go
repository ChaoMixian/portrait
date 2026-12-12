package transport

import (
	"net"
	"net/netip"
	"slices"
	"sync/atomic"

	"portrait/internal/topology"
)

var (
	cgnatPrefix  = netip.MustParsePrefix("100.64.0.0/10")
	fakeIPRanges atomic.Pointer[[]netip.Prefix]
)

func init() {
	if _, err := SetFakeIPRanges(topology.DefaultFakeIPRanges); err != nil {
		panic(err)
	}
}

// SetFakeIPRanges replaces the Fake-IP ranges excluded from path discovery. It
// reports whether the effective set changed.
func SetFakeIPRanges(values []string) (bool, error) {
	normalized, err := topology.NormalizeCIDRs(values)
	if err != nil {
		return false, err
	}
	prefixes := make([]netip.Prefix, 0, len(normalized))
	for _, value := range normalized {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	if current := fakeIPRanges.Load(); current != nil && slices.Equal(*current, prefixes) {
		return false, nil
	}
	fakeIPRanges.Store(&prefixes)
	return true, nil
}

// isIgnoredInterfaceIP excludes proxy Fake-IP pools (configurable) and the
// RFC 6598 CGNAT range used by overlay TUN devices.
func isIgnoredInterfaceIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if cgnatPrefix.Contains(addr) {
		return true
	}
	if ranges := fakeIPRanges.Load(); ranges != nil {
		for _, prefix := range *ranges {
			if prefix.Contains(addr) {
				return true
			}
		}
	}
	return false
}
