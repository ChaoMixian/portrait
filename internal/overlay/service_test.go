package overlay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestServiceThroughRelayAndLocal(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": false, "B": true, "C": false})
	cluster.applyAll()
	greet := func(ctx context.Context, args json.RawMessage) (ServiceSession, error) {
		var req struct{ Name string }
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, err
		}
		from := ServiceOrigin(ctx)
		return func(stream net.Conn) {
			_, _ = io.WriteString(stream, "hello "+req.Name+" from "+from)
		}, nil
	}
	cluster.nodes["A"].engine.RegisterService("greet", greet)
	cluster.nodes["C"].engine.RegisterService("greet", greet)
	waitForLink(t, cluster.nodes["A"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["C"], cluster.nodes["B"])
	waitForLink(t, cluster.nodes["B"], cluster.nodes["C"])

	read := func(from, to string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, err := cluster.nodes[from].engine.DialService(ctx, to, "greet", map[string]string{"Name": from})
		if err != nil {
			t.Fatalf("dial %s -> %s: %v", from, to, err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		out, _ := io.ReadAll(conn)
		return string(out)
	}
	if got := read("A", "C"); got != "hello A from A" {
		t.Fatalf("relayed service = %q", got)
	}
	if got := read("A", "A"); got != "hello A from A" {
		t.Fatalf("local service = %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cluster.nodes["A"].engine.DialService(ctx, "B", "greet", nil); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("missing service error = %v", err)
	}
}

func TestRelayExcludesVisitedAndDispatchesOnce(t *testing.T) {
	cluster := newTestCluster(t, map[string]bool{"A": false, "B": true, "C": true, "D": false})
	cluster.applyAll()
	client := cluster.nodes["A"].engine
	candidates := client.relayCandidates([]string{"D"}, []string{"B"})
	if len(candidates) != 1 || candidates[0] != "C" {
		t.Fatalf("unexpected relay candidates %v", candidates)
	}
	var calls atomic.Int32
	cluster.nodes["D"].engine.RegisterService("once", func(context.Context, json.RawMessage) (ServiceSession, error) {
		calls.Add(1)
		return nil, errors.New("request rejected")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := client.DialService(ctx, "D", "once", nil)
	if err == nil || !strings.Contains(err.Error(), "request rejected") || calls.Load() != 1 {
		t.Fatalf("service invoked %d times, error %v", calls.Load(), err)
	}
}
