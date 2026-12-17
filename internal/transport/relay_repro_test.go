package transport

import (
	"net"
	"testing"
	"time"

	"portrait/internal/topology"
)

type relayTestMux struct{ streamMux }

func (relayTestMux) CloseChan() <-chan struct{} { return nil }

func TestRelayRepairWaitsForHeartbeat(t *testing.T) {
	for _, test := range []struct {
		name    string
		rtt     int64
		silence time.Duration
		lossy   bool
	}{
		{"high RTT", 160, 840 * time.Millisecond, false},
		{"recent loss", 25, 975 * time.Millisecond, true},
		{"late active probe", 36, 663 * time.Millisecond, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Now()
			service := newRelayTestService()
			peer := newPeerSession(sessionKey{"dst", topology.MeshUDP}, false, relayTestMux{})
			service.peers[peer.sessionKey] = peer
			peer.rttMs.Store(test.rtt)
			if test.lossy {
				peer.lossyUntil.Store(now.Add(6 * time.Second).UnixNano())
			}
			peer.lastPong.Store(now.Add(-test.silence).UnixNano())
			peer.lastProbe.Store(now.Add(-499 * time.Millisecond).UnixNano())
			destination := service.magic.routes["dst"]
			service.chooseRelayLocked(destination, now.Add(-time.Second))
			service.repairUDP(peer, now)
			if destination.relayID != "r1" || len(destination.relayFailures) != 0 {
				t.Fatalf("short pause displaced primary relay: %s", destination.relayID)
			}
			service.repairUDP(peer, now.Add(pingInterval))
			if destination.relayID != "r2" {
				t.Fatal("missed heartbeat did not trigger failover")
			}
			service.repairUDP(peer, now.Add(5*time.Second))
			if destination.relayID != "r2" {
				t.Fatal("repeated stalls rotated through cooling relays")
			}
		})
	}
}

func newRelayTestService() *Service {
	service := &Service{
		peers: make(map[sessionKey]*peerSession),
		magic: &magicConn{routes: map[string]*peerRoute{"dst": {peerAddr: peerAddr{"dst"}}}},
	}
	addTestRelay(service, "r1", 1)
	addTestRelay(service, "r2", 2)
	return service
}

func addTestRelay(service *Service, name string, port int) {
	key := sessionKey{name, topology.MeshUDP}
	service.peers[key] = newPeerSession(key, false, relayTestMux{})
	service.magic.routes[name] = &peerRoute{
		peerAddr:       peerAddr{name},
		directAddr:     &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port},
		directVerified: true,
		directLastSeen: time.Now(),
		directSince:    time.Now(),
	}
}

func TestRelayUnavailableAndRecovery(t *testing.T) {
	now := time.Now()
	service := newRelayTestService()
	destination := service.magic.routes["dst"]
	check := func(want string) {
		t.Helper()
		addr := service.chooseRelayLocked(destination, now)
		if destination.relayID != want || addr != service.magic.routes[want].directAddr || destination.relayAddr != addr {
			t.Errorf("selected %s (%v), cached %v, want %s (%v)", destination.relayID, addr, destination.relayAddr, want, service.magic.routes[want].directAddr)
		}
	}
	check("r1")
	service.magic.rejectRelay("dst", "r1", now)
	check("r2")
	for range 6 {
		now = now.Add(100 * time.Millisecond)
		service.magic.rejectRelay("dst", "r2", now)
		check("r2")
	}
	addTestRelay(service, "r2", 22)
	check("r2")
	destination.learnedRelay = service.magic.routes["r1"].directAddr
	destination.relayLastSeen = now.Add(-time.Second)
	check("r2")
	addTestRelay(service, "r3", 3)
	check("r3")
	service.magic.forgetRelay("r3")
	delete(service.peers, sessionKey{"r3", topology.MeshUDP})
	check("r1")
	now = now.Add(13 * time.Second)
	service.magic.rejectRelay("dst", "r1", now)
	check("r2")
}

func TestRelayRepairSkipsIndirectSecondHop(t *testing.T) {
	service := newRelayTestService()
	now := time.Now()
	destination := service.magic.routes["dst"]
	indirect := topology.NodeTelemetry{
		Online:       true,
		LastSeenUnix: now.Unix(),
		NATType:      string(topology.MeshNATPublic),
		PeerPaths:    map[string]topology.PeerPath{"dst": {Mode: topology.MeshPathRelayed, RelayNodeID: "r1"}},
	}
	service.telemetry = map[string]topology.NodeTelemetry{"r2": indirect}
	service.chooseRelayLocked(destination, now)
	if destination.relayID != "r1" {
		t.Fatal("selected a relay that itself relies on the primary")
	}
	service.magic.rejectRelay("dst", "r1", now)
	service.chooseRelayLocked(destination, now)
	if destination.relayID != "r1" {
		t.Fatal("single-hop relay frames cannot traverse another relay")
	}
	indirect.PeerPaths["dst"] = topology.PeerPath{Mode: topology.MeshPathDirect, Transport: "quic"}
	service.chooseRelayLocked(destination, now)
	if destination.relayID != "r2" {
		t.Fatal("recovered alternative remained ineligible")
	}
	indirect.LastSeenUnix = now.Add(-time.Minute).Unix()
	indirect.PeerPaths["dst"] = topology.PeerPath{Mode: topology.MeshPathRelayed, RelayNodeID: "r1"}
	service.telemetry["r2"] = indirect
	destination.relayID = "r1"
	service.chooseRelayLocked(destination, now)
	if destination.relayID != "r2" {
		t.Fatal("stale telemetry suppressed a potential relay")
	}
}

func TestRelayForwardsDuringOwnSessionRepair(t *testing.T) {
	const source = "aaaa1111aaaa1111"
	const target = "bbbb2222bbbb2222"
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	destination := listen()
	relay, err := newMagicConn(listen(), "cccc3333cccc3333", []byte("test"))
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{magic: relay, peers: make(map[sessionKey]*peerSession), blockDirect: make(map[string]bool)}
	addTestRelay(service, "other", 1)
	peer := newPeerSession(sessionKey{target, topology.MeshUDP}, false, relayTestMux{})
	service.peers[peer.sessionKey] = peer
	peer.lastPong.Store(time.Now().Add(-2 * time.Second).UnixNano())
	addr := destination.LocalAddr().(*net.UDPAddr)
	sender := listen().LocalAddr().(*net.UDPAddr)
	to, _ := nodeIDToBytes(target)
	direct := make([]byte, directHeaderLen+1)
	direct[0] = pktDirectQUIC
	copy(direct[1:], to[:])
	relay.handleDirectQUIC(direct, addr)
	if relay.routes[target].provisionalAddr == nil {
		t.Fatal("expected a provisional address before discovery")
	}
	relay.recordVerifiedDirect(source, sender, time.Millisecond, true)
	relay.recordVerifiedDirect(target, addr, time.Millisecond, true)
	route := relay.routes[target]
	since := route.directSince
	now := time.Now()
	service.repairUDP(peer, now)
	if route.directSince != since {
		t.Fatal("starting repair overwrote the direct path timestamp")
	}
	if route.directLive(now) || route.directLive(now.Add(2*time.Second)) {
		t.Fatal("stalled local session did not move to its backup")
	}
	if route.directReachable(now.Add(time.Second)) {
		t.Fatal("unconfirmed forwarding route outlived the repair window")
	}
	if route.provisionalAddr != nil {
		t.Error("old provisional address can bypass the forwarding deadline")
	}
	if relay.verifiedSource(direct, addr.AddrPort()) != nil {
		t.Error("retained address bypassed discovery during repair")
	}
	probed := false
	relay.onUnverifiedDirect = func(id string, remote *net.UDPAddr) {
		probed = id == target && udpAddrEqual(remote, addr)
	}
	relay.handleDirectQUIC(direct, addr)
	if !probed || route.directLive(now.Add(time.Second)) {
		t.Error("direct traffic during repair should trigger a new probe")
	}
	from, _ := nodeIDToBytes(source)
	frame := make([]byte, relayHeaderLen+1)
	frame[0] = pktRelayQUIC
	copy(frame[1:], from[:])
	copy(frame[1+nodeIDRawLen:], to[:])
	mac := relay.relayMAC(frame[:1+2*nodeIDRawLen], frame[relayHeaderLen:])
	copy(frame[1+2*nodeIDRawLen:], mac[:])
	misses := 0
	relay.onRelayMiss = func(sender, target string) { misses++ }
	for range 2 {
		relay.handleRelayQUIC(frame, sender.AddrPort())
		if misses != 0 {
			t.Fatal("local session repair rejected an unrelated forwarded packet")
		}
		_ = destination.SetReadDeadline(time.Now().Add(time.Second))
		if _, _, err := destination.ReadFromUDP(make([]byte, len(frame))); err != nil {
			t.Fatal(err)
		}
		relay.recordVerifiedDirect(target, addr, time.Millisecond, true)
	}
	slower := listen().LocalAddr().(*net.UDPAddr)
	relay.recordVerifiedDirect(target, slower, 100*time.Millisecond, true)
	if !udpAddrEqual(route.directAddr, addr) {
		t.Fatal("a late, slower response displaced the reverified address during repair")
	}
	if route.directLive(now) || !route.directLive(now.Add(time.Second)) {
		t.Fatal("a new verified probe did not restore direct UDP")
	}
	service.SetBlockDirectPeer(target, true)
	relay.handleRelayQUIC(frame, sender.AddrPort())
	if misses != 1 {
		t.Fatal("a blocked route was still used for forwarding")
	}
}
