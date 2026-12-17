package transport

import (
	"net"
	"net/netip"
	"testing"

	"github.com/sagernet/sing/common/control"
)

func TestRoamSnapshotIgnoresOrder(t *testing.T) {
	ipv4 := netip.MustParsePrefix("192.168.1.5/24")
	ipv6 := netip.MustParsePrefix("2001:db8::1/64")
	wifi := control.Interface{Index: 1, Name: "en0", Addresses: []netip.Prefix{ipv6, ipv4}}
	wired := control.Interface{Index: 2, Name: "en1"}
	interfaces := []control.Interface{wired, wifi}
	initial := snapshotInterfaces(&wifi, nil, interfaces)
	if interfaces[0].Index != wired.Index || wifi.Addresses[0] != ipv6 {
		t.Fatal("snapshot reordered the interface finder's data")
	}
	wifi.Addresses = []netip.Prefix{ipv4, ipv6}
	if !initial.equal(snapshotInterfaces(&wifi, nil, []control.Interface{wifi, wired})) {
		t.Fatal("interface or address order caused a network refresh")
	}
	if initial.equal(snapshotInterfaces(&wired, nil, interfaces)) || initial.equal(snapshotInterfaces(&wifi, &wifi, interfaces)) {
		t.Fatal("missed a default route or uplink change")
	}
	if initial.equal(snapshotInterfaces(&wifi, nil, []control.Interface{wifi})) {
		t.Fatal("missed a removed interface")
	}
}

func TestRoamSnapshotOwnsInterfaceData(t *testing.T) {
	wifi := control.Interface{
		Index:        1,
		HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 1},
		Addresses:    []netip.Prefix{netip.MustParsePrefix("192.168.1.5/24")},
	}
	snapshot := func() networkSnapshot {
		return snapshotInterfaces(&wifi, nil, []control.Interface{wifi})
	}
	initial := snapshot()
	wifi.Addresses[0] = netip.MustParsePrefix("192.168.1.6/24")
	if initial.equal(snapshot()) {
		t.Fatal("missed a new local address")
	}
	updated := snapshot()
	wifi.HardwareAddr[5]++
	if updated.equal(snapshot()) {
		t.Fatal("missed a hardware address change")
	}
}
