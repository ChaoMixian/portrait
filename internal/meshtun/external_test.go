//go:build with_gvisor

package meshtun

import (
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type testPackets struct {
	done chan struct{}
	once sync.Once
}

func (p *testPackets) Read([]byte) (int, error)    { <-p.done; return 0, io.EOF }
func (p *testPackets) Write(b []byte) (int, error) { return len(b), nil }
func (p *testPackets) Close() error                { p.once.Do(func() { close(p.done) }); return nil }

func TestExternalTUNLifecycle(t *testing.T) {
	packets := &testPackets{done: make(chan struct{})}
	var configuration InterfaceConfig
	device, err := Start(Options{
		SelfAddr: netip.MustParseAddr("100.64.0.2"), Prefix: netip.MustParsePrefix("100.64.0.0/10"),
		Open: func(config InterfaceConfig) (io.ReadWriteCloser, error) { configuration = config; return packets, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if configuration.Address.String() != "100.64.0.2" || configuration.Prefix.String() != "100.64.0.0/10" || configuration.MTU != 1500 {
		t.Fatalf("configuration: %+v", configuration)
	}
	if !device.Alive() {
		t.Fatal("external TUN should be alive")
	}
	done := make(chan error, 1)
	go func() { done <- device.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("TUN shutdown blocked")
	}
	select {
	case <-packets.done:
	default:
		t.Fatal("packet channel was leaked")
	}
	if err = device.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExternalTUNRejectsInvalidConfigBeforeOpening(t *testing.T) {
	called := false
	_, err := Start(Options{SelfAddr: netip.MustParseAddr("192.0.2.1"), Open: func(InterfaceConfig) (io.ReadWriteCloser, error) { called = true; return nil, nil }})
	if err == nil || called {
		t.Fatal("invalid address reached native VPN")
	}
}

func TestExternalTUNForwardsICMPPackets(t *testing.T) {
	kernel, user := net.Pipe()
	defer kernel.Close()
	self := netip.MustParseAddr("100.64.0.2")
	peer := netip.MustParseAddr("100.64.0.3")
	pinger := &fakePinger{calls: make(chan string, 1)}
	device, err := Start(Options{SelfAddr: self, Pinger: pinger,
		Resolve: func(addr netip.Addr) (string, bool) { return "peer", addr == peer },
		Open:    func(InterfaceConfig) (io.ReadWriteCloser, error) { return user, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	_ = kernel.SetDeadline(time.Now().Add(2 * time.Second))
	request := buildTestICMPEchoRequest(self, peer, 123, 4, []byte("native-vpn"))
	if _, err = kernel.Write(request); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 1500)
	n, err := kernel.Read(response)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(request) || response[20] != 0 || string(response[28:n]) != "native-vpn" {
		t.Fatalf("invalid ICMP reply: %x", response[:n])
	}
	select {
	case node := <-pinger.calls:
		if node != "peer" {
			t.Fatal(node)
		}
	default:
		t.Fatal("mesh pinger was not used")
	}
}

func TestExternalCloseUnblocksWrites(t *testing.T) {
	kernel, user := net.Pipe()
	defer kernel.Close()
	self := netip.MustParseAddr("100.64.0.2")
	peer := netip.MustParseAddr("100.64.0.3")
	pinger := &fakePinger{calls: make(chan string, 1)}
	device, err := Start(Options{SelfAddr: self, Pinger: pinger,
		Resolve: func(addr netip.Addr) (string, bool) { return "peer", addr == peer },
		Open:    func(InterfaceConfig) (io.ReadWriteCloser, error) { return user, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = kernel.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err = kernel.Write(buildTestICMPEchoRequest(self, peer, 123, 4, []byte("unread"))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pinger.calls:
	case <-time.After(time.Second):
		t.Fatal("packet did not reach stack")
	}
	done := make(chan struct{})
	go func() { _ = device.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("native write blocked shutdown")
	}
}
