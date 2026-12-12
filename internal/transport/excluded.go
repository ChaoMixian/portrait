package transport

import (
	"net"
	"net/netip"
	"slices"
	"sync/atomic"

	"portrait/internal/topology"
)

var (
	cgnatPrefix    = netip.MustParsePrefix("100.64.0.0/10")
	meshPrefix     atomic.Pointer[netip.Prefix]
	excludedRanges atomic.Pointer[[]netip.Prefix]
)

func init() {
	if _, err := SetExcludedRanges(topology.DefaultExcludedRanges); err != nil {
		panic(err)
	}
	if _, err := SetMeshCIDR(topology.DefaultMeshCIDR); err != nil {
		panic(err)
	}
}

// SetMeshCIDR sets the mesh TUN CIDR so its addresses are never advertised as
// underlay path candidates. It reports whether the effective CIDR changed.
func SetMeshCIDR(cidr string) (bool, error) {
	normalized, err := topology.NormalizeMeshCIDR(cidr)
	if err != nil {
		return false, err
	}
	prefix := netip.MustParsePrefix(normalized)
	if current := meshPrefix.Load(); current != nil && *current == prefix {
		return false, nil
	}
	meshPrefix.Store(&prefix)
	return true, nil
}

// SetExcludedRanges replaces the ranges excluded from path discovery. It
// reports whether the effective set changed.
func SetExcludedRanges(values []string) (bool, error) {
	normalized, err := topology.NormalizeCIDRs(values)
	if err != nil {
		return false, err
	}
	prefixes := make([]netip.Prefix, 0, len(normalized))
	for _, value := range normalized {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	if current := excludedRanges.Load(); current != nil && slices.Equal(*current, prefixes) {
		return false, nil
	}
	excludedRanges.Store(&prefixes)
	return true, nil
}

// isIgnoredInterfaceIP excludes the configured ranges and the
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
	if mesh := meshPrefix.Load(); mesh != nil && mesh.Contains(addr) {
		return true
	}
	if ranges := excludedRanges.Load(); ranges != nil {
		for _, prefix := range *ranges {
			if prefix.Contains(addr) {
				return true
			}
		}
	}
	return false
}
