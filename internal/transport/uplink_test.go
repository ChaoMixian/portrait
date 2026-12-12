package transport

import (
	"net"
	"net/netip"
	"testing"

	"github.com/sagernet/sing/common/control"
)

func TestIsPhysicalInterface(t *testing.T) {
	cases := []struct {
		name  string
		iface *control.Interface
		want  bool
	}{
		{
			name:  "nil",
			iface: nil,
			want:  false,
		},
		{
			name: "physical-lan",
			iface: &control.Interface{
				Index:     2,
				Name:      "en0",
				Flags:     net.FlagUp | net.FlagBroadcast | net.FlagMulticast,
				Addresses: []netip.Prefix{netip.MustParsePrefix("192.168.1.5/24")},
			},
			want: true,
		},
		{
			name: "point-to-point-tun",
			iface: &control.Interface{
				Index:     5,
				Name:      "utun5",
				Flags:     net.FlagUp | net.FlagPointToPoint,
				Addresses: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")},
			},
			want: false,
		},
		{
			name: "excluded-range-wintun",
			iface: &control.Interface{
				Index:     6,
				Name:      "Clash",
				Flags:     net.FlagUp | net.FlagBroadcast,
				Addresses: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/15")},
			},
			want: false,
		},
		{
			name: "loopback",
			iface: &control.Interface{
				Index:     1,
				Name:      "lo0",
				Flags:     net.FlagUp | net.FlagLoopback,
				Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := isPhysicalInterface(tc.iface); got != tc.want {
			t.Errorf("%s: isPhysicalInterface = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestApplyUplinkBindAndUnbind(t *testing.T) {
	finder := control.NewDefaultInterfaceFinder()
	if err := finder.Update(); err != nil {
		t.Fatalf("finder.Update: %v", err)
	}
	var physical *control.Interface
	for _, iface := range finder.Interfaces() {
		copyIface := iface
		if isPhysicalInterface(&copyIface) {
			physical = &copyIface
			break
		}
	}
	if physical == nil {
		t.Skip("no physical interface available")
	}
	for _, addr := range []string{"0.0.0.0:0", "[::]:0"} {
		udpAddr, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			continue
		}
		conn, err := net.ListenUDP("udp", udpAddr)
		if err != nil {
			continue
		}
		if err := applyUplinkBind(conn, finder, physical); err != nil {
			_ = conn.Close()
			t.Fatalf("bind %s to %s: %v", addr, physical.Name, err)
		}
		if err := applyUplinkBind(conn, finder, nil); err != nil {
			_ = conn.Close()
			t.Fatalf("unbind %s: %v", addr, err)
		}
		_ = conn.Close()
	}
}
