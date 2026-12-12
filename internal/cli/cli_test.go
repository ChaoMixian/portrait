package cli

import (
	"bytes"
	"strings"
	"testing"

	"portrait/internal/topology"
)

func sample() topology.Snapshot {
	return topology.Snapshot{
		SelfID: "aaaa1111",
		Config: topology.NetworkConfig{NetworkName: "Home"},
		Nodes: []topology.Node{
			{ID: "aaaa1111", Name: "macbook", MeshIP: "100.64.0.1"},
			{ID: "bbbb2222", Name: "zyr", MeshIP: "100.64.0.2"},
			{ID: "cccc3333", Name: "a1natas", MeshIP: "100.64.0.3"},
			{ID: "cccc4444", Name: "a1natas-backup", MeshIP: "100.64.0.4"},
		},
		Telemetry: map[string]topology.NodeTelemetry{
			"bbbb2222": {Online: true, Services: []string{"shell", "files"}, PeerRTTMs: map[string]int64{"cccc3333": 12}},
			"cccc3333": {Online: true},
		},
		Mesh: &topology.MeshStatus{Peers: map[string]topology.MeshPeerStatus{
			"bbbb2222": {Mode: topology.MeshPathDirect, RTTMs: 20},
			"cccc3333": {Mode: topology.MeshPathRelayed, RelayNodeID: "bbbb2222"},
		}},
	}
}

func TestResolveNode(t *testing.T) {
	snap := sample()
	for query, want := range map[string]string{
		"zyr": "bbbb2222", "ZYR": "bbbb2222", "100.64.0.3": "cccc3333", "bbbb": "bbbb2222",
		"a1natas": "cccc3333", "a1natas-b": "cccc4444", "mac": "aaaa1111",
	} {
		node, err := ResolveNode(snap, query)
		if err != nil || node.ID != want {
			t.Fatalf("ResolveNode(%q) = %v, %v; want %s", query, node.ID, err, want)
		}
	}
	if _, err := ResolveNode(snap, "cccc"); err == nil || !strings.Contains(err.Error(), "matches") {
		t.Fatalf("ambiguous prefix should list candidates, got %v", err)
	}
	if _, err := ResolveNode(snap, "nope"); err == nil || !strings.Contains(err.Error(), "machines:") {
		t.Fatalf("unknown machine should list machines, got %v", err)
	}
}

func TestPathAndTable(t *testing.T) {
	snap := sample()
	if p := PathTo(snap, "cccc3333"); p.String() != "relayed via zyr" || p.Latency() != "~32ms" {
		t.Fatalf("relayed path = %q %q", p.String(), p.Latency())
	}
	var out bytes.Buffer
	WriteStatus(&out, snap)
	text := out.String()
	for _, want := range []string{"Home  (3/4 machines online)", "macbook *", "direct", "20ms", "shell,files", "offline"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output missing %q:\n%s", want, text)
		}
	}
}
