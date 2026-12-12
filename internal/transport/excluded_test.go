package transport

import (
	"net"
	"testing"

	"portrait/internal/topology"
)

func TestExcludedRangesConfigurable(t *testing.T) {
	t.Cleanup(func() { _, _ = SetExcludedRanges(topology.DefaultExcludedRanges) })

	if !isIgnoredInterfaceIP(net.ParseIP("198.18.0.7")) || !isIgnoredInterfaceIP(net.ParseIP("100.64.1.2")) {
		t.Fatal("default ranges should ignore 198.18.0.0/15 and CGNAT")
	}
	changed, err := SetExcludedRanges([]string{"28.0.0.0/8", "fd00::/8"})
	if err != nil || !changed {
		t.Fatalf("set ranges changed=%v err=%v", changed, err)
	}
	if isIgnoredInterfaceIP(net.ParseIP("198.18.0.7")) {
		t.Fatal("198.18.0.0/15 should no longer be ignored")
	}
	if !isIgnoredInterfaceIP(net.ParseIP("28.1.2.3")) || !isIgnoredInterfaceIP(net.ParseIP("fd12::1")) {
		t.Fatal("custom ranges should be ignored")
	}
	if !isIgnoredInterfaceIP(net.ParseIP("100.64.1.2")) {
		t.Fatal("CGNAT is always ignored")
	}
	if changed, _ := SetExcludedRanges([]string{"28.0.0.0/8", "fd00::/8"}); changed {
		t.Fatal("identical ranges should not report a change")
	}
	if _, err := SetExcludedRanges([]string{"bogus"}); err == nil {
		t.Fatal("invalid CIDR should fail")
	}
	if _, err := SetExcludedRanges(nil); err != nil || isIgnoredInterfaceIP(net.ParseIP("28.1.2.3")) {
		t.Fatal("empty list disables the filter")
	}
}
