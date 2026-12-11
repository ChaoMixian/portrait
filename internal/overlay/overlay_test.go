package overlay

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"portrait/internal/topology"
)

func TestTCPWirePublicToPublic(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "B", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "B", TargetPortID: "target", Enabled: true, Priority: 10,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	dialEcho(t, listenAddr, "hello-overlay")
	waitFor(t, 3*time.Second, "uplink stats", func() bool {
		stats := cluster.nodes["A"].engine.CollectWireStats()
		return stats["wire"].UplinkBytes >= int64(len("hello-overlay"))
	})
}

func TestTCPWirePublicToNAT(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": false})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "B", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "B", TargetPortID: "target", Enabled: true,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["B"], cluster.nodes["A"])

	dialEcho(t, listenAddr, "nat-inbound")
}

func TestNATToNATAutoRelay(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": false, "B": true, "C": false})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "C", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "C", TargetPortID: "target", Enabled: true,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["C"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["B"], cluster.nodes["C"])

	dialEcho(t, listenAddr, "relayed-nat")
}

func TestExplicitVia(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": false, "B": true, "C": false})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "C", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "C", TargetPortID: "target", ViaNodeIDs: []string{"B"},
		Enabled: true,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["C"], cluster.nodes["B"])

	dialEcho(t, listenAddr, "explicit-via")
}

func TestUDPWireEcho(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	echo := newUDPEcho(t)
	listenAddr := freeUDPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "udp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "B", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "B", TargetPortID: "target", Enabled: true,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	conn, err := net.DialTimeout("udp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial udp wire: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	payload := []byte("udp-datagram")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write udp: %v", err)
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read udp: %v", err)
	}
	if string(buf[:n]) != string(payload) {
		t.Fatalf("udp echo = %q, want %q", buf[:n], payload)
	}
}

func TestLocalProxyRulesSOCKSAndHTTP(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true, "C": true})
	echoB := newTCPEcho(t)
	echoC := newTCPEcho(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "origin-ok")
	}))
	t.Cleanup(origin.Close)

	listenAddr := freeTCPAddr(t)
	_, portBText, _ := net.SplitHostPort(echoB.addr)
	_, portCText, _ := net.SplitHostPort(echoC.addr)
	cluster.addPort(topology.Port{
		ID: "proxy", NodeID: "A", Kind: topology.PortLocalProxy, ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{ID: "exitB", NodeID: "B", Kind: topology.PortDirectExit})
	cluster.addPort(topology.Port{ID: "exitC", NodeID: "C", Kind: topology.PortDirectExit})
	cluster.addWire(topology.Wire{
		ID: "wire-b", SourceNodeID: "A", SourcePortID: "proxy",
		TargetNodeID: "B", TargetPortID: "exitB", Enabled: true, Priority: 10,
		Rule: &topology.RuleMatch{Ports: portBText},
	})
	cluster.addWire(topology.Wire{
		ID: "wire-c", SourceNodeID: "A", SourcePortID: "proxy",
		TargetNodeID: "C", TargetPortID: "exitC", Enabled: true, Priority: 20,
		Rule: &topology.RuleMatch{Ports: portCText},
	})
	cluster.addWire(topology.Wire{
		ID: "wire-default", SourceNodeID: "A", SourcePortID: "proxy",
		TargetNodeID: "B", TargetPortID: "exitB", Enabled: true, Priority: 30,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["A"], cluster.nodes["C"])

	socks := socksConnect(t, listenAddr, echoB.addr)
	echoOnce(t, socks, "through-socks")
	_ = socks.Close()

	httpTunnel := httpConnect(t, listenAddr, echoC.addr)
	echoOnce(t, httpTunnel, "through-connect")
	_ = httpTunnel.Close()

	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL(t, listenAddr))},
		Timeout:   5 * time.Second,
	}
	response, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("plain http proxy request: %v", err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatalf("read plain http response: %v", err)
	}
	if string(body) != "origin-ok" {
		t.Fatalf("plain http body = %q", body)
	}

	waitFor(t, 3*time.Second, "proxy wire stats", func() bool {
		stats := cluster.nodes["A"].engine.CollectWireStats()
		return stats["wire-b"].UplinkBytes > 0 &&
			stats["wire-c"].UplinkBytes > 0 &&
			stats["wire-default"].UplinkBytes > 0
	})
}

func TestDialNodeErrorPropagation(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve refused target: %v", err)
	}
	refused := reserved.Addr().String()
	_ = reserved.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := cluster.nodes["A"].engine.DialNode(ctx, "B", nil, "tcp", refused)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("expected nil connection")
	}
	if err == nil {
		t.Fatal("expected refused target error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "refused") {
		t.Fatalf("error = %q, want connection refused", err)
	}
}

func TestApplyIdempotentAndClose(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "target", NodeID: "B", Kind: topology.PortLocalService,
		TargetAddr: echo.addr,
	})
	cluster.addWire(topology.Wire{
		ID: "wire", SourceNodeID: "A", SourcePortID: "source",
		TargetNodeID: "B", TargetPortID: "target", Enabled: true,
	})
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	conn, err := net.DialTimeout("tcp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial wire listener: %v", err)
	}
	defer conn.Close()
	echoOnce(t, conn, "before-reapply")

	cluster.applyAll()
	echoOnce(t, conn, "after-reapply")

	other, err := net.DialTimeout("tcp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial after reapply: %v", err)
	}
	defer other.Close()
	echoOnce(t, other, "new-connection")

	for _, id := range []string{"A", "B"} {
		id := id
		done := make(chan error, 1)
		go func() { done <- cluster.nodes[id].engine.Close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("close %s: %v", id, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("close %s hung", id)
		}
	}
}

func TestSharedForwardListenerConflict(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true, "C": true})
	echoB := newTCPEcho(t)
	echoC := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.addPort(topology.Port{
		ID: "source-a", NodeID: "A", Kind: topology.PortPublicListener,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{
		ID: "source-b", NodeID: "A", Kind: topology.PortLocalForward,
		Protocol: "tcp", ListenAddr: listenAddr,
	})
	cluster.addPort(topology.Port{ID: "target-b", NodeID: "B", Kind: topology.PortLocalService, TargetAddr: echoB.addr})
	cluster.addPort(topology.Port{ID: "target-c", NodeID: "C", Kind: topology.PortLocalService, TargetAddr: echoC.addr})
	cluster.addWire(topology.Wire{
		ID: "wire-a", SourceNodeID: "A", SourcePortID: "source-a",
		TargetNodeID: "B", TargetPortID: "target-b", Enabled: true, Priority: 1,
	})
	cluster.addWire(topology.Wire{
		ID: "wire-b", SourceNodeID: "A", SourcePortID: "source-b",
		TargetNodeID: "C", TargetPortID: "target-c", Enabled: true, Priority: 2,
	})
	err := cluster.apply("A")
	if err == nil {
		t.Fatal("expected shared listener conflict")
	}
	running, lastErr := cluster.nodes["A"].engine.Status()
	if !running || lastErr == "" {
		t.Fatalf("status = %v, %q; want running with last error", running, lastErr)
	}
	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("first listener was not kept: %v", err)
	}
	defer conn.Close()
	echoOnce(t, conn, "first-priority")
}

func TestRuleMatching(t *testing.T) {
	rule := &topology.RuleMatch{
		Domains: []string{"example.com"},
		IPs:     []string{"10.0.0.0/8"},
		Ports:   "80,443,1000-2000",
	}
	if !ruleMatches(rule, "a.example.com", 1500) {
		t.Fatal("expected domain suffix and port range to match")
	}
	if !ruleMatches(&topology.RuleMatch{IPs: []string{"10.0.0.0/8"}, Ports: "443"}, "10.2.3.4", 443) {
		t.Fatal("expected CIDR to match")
	}
	if !ruleMatches(rule, "10.2.3.4", 443) {
		t.Fatal("expected address matchers to be alternatives")
	}
	if ruleMatches(rule, "example.org", 443) {
		t.Fatal("did not expect domain mismatch")
	}
	if !portMatches("80, 443, 1000-2000", 1999) {
		t.Fatal("expected port range to match")
	}
	if portMatches("80,443", 81) {
		t.Fatal("did not expect port to match")
	}
}
