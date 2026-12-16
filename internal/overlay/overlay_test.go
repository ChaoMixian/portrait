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

func TestForwardPublicToPublic(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.forward("conn", "A", listenAddr, "B", echo.addr)
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	dialEcho(t, listenAddr, "hello-overlay")
	waitFor(t, 3*time.Second, "uplink stats", func() bool {
		stats := cluster.nodes["A"].engine.CollectConnectionStats()
		return stats["conn"].UplinkBytes >= int64(len("hello-overlay"))
	})
}

func TestForwardPublicToNAT(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": false})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.forward("conn", "A", listenAddr, "B", echo.addr)
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["B"], cluster.nodes["A"])

	dialEcho(t, listenAddr, "nat-inbound")
}

func TestNATToNATAutoRelay(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": false, "B": true, "C": false})
	echo := newTCPEcho(t)
	listenAddr := freeTCPAddr(t)
	cluster.forward("conn", "A", listenAddr, "C", echo.addr)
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
	cluster.forward("conn", "A", listenAddr, "C", echo.addr, "B")
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["C"], cluster.nodes["B"])

	dialEcho(t, listenAddr, "explicit-via")
	for _, protocol := range []topology.MeshTransport{topology.MeshTCP, topology.MeshUDP} {
		cluster.conns[0].MeshTransport = protocol
		cluster.applyAll()
		dialEcho(t, listenAddr, string(protocol))
		for _, id := range []string{"A", "B"} {
			tr := cluster.nodes[id].fake.transport
			tr.mu.Lock()
			got := tr.lastProtocol
			tr.mu.Unlock()
			if got != protocol {
				t.Fatalf("hop %s got %q, want %q", id, got, protocol)
			}
		}
	}
}

func TestProxySOCKSAndHTTP(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": true, "B": true})
	echo := newTCPEcho(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "origin-ok")
	}))
	t.Cleanup(origin.Close)

	listenAddr := freeTCPAddr(t)
	cluster.proxy("proxy", "A", listenAddr, "B")
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	socks := socksConnect(t, listenAddr, echo.addr)
	echoOnce(t, socks, "through-socks")
	_ = socks.Close()

	httpTunnel := httpConnect(t, listenAddr, echo.addr)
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

	waitFor(t, 3*time.Second, "proxy stats", func() bool {
		return cluster.nodes["A"].engine.CollectConnectionStats()["proxy"].UplinkBytes > 0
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
	cluster.forward("conn", "A", listenAddr, "B", echo.addr)
	cluster.applyAll()
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])

	conn, err := net.DialTimeout("tcp", listenAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial listener: %v", err)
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
	cluster.forward("conn-a", "A", listenAddr, "B", echoB.addr)
	cluster.forward("conn-b", "A", listenAddr, "C", echoC.addr)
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
	echoOnce(t, conn, "first-by-id")
}
