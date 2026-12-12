package tui

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"portrait/internal/topology"
)

func sample() topology.Snapshot {
	return topology.Snapshot{
		SelfID: "a",
		Config: topology.NetworkConfig{NetworkName: "Home"},
		Nodes:  []topology.Node{{ID: "a", Name: "macbook"}, {ID: "b", Name: "zyr"}, {ID: "c", Name: "nas"}},
		Ports: []topology.Port{
			{ID: "l", NodeID: "b", Kind: topology.PortPublicListener, ListenAddr: "0.0.0.0:8082"},
			{ID: "s", NodeID: "a", Kind: topology.PortLocalService, TargetAddr: "127.0.0.1:8080"},
		},
		Wires: []topology.Wire{{ID: "w", Name: "web", SourceNodeID: "b", SourcePortID: "l", TargetNodeID: "a", TargetPortID: "s", Enabled: true}},
		Telemetry: map[string]topology.NodeTelemetry{
			"a": {Online: true, Services: []string{"shell"}},
			"b": {Online: true, Services: []string{"shell"}, PeerRTTMs: map[string]int64{"c": 12}},
		},
		Mesh: &topology.MeshStatus{Peers: map[string]topology.MeshPeerStatus{"b": {Mode: topology.MeshPathDirect, RTTMs: 20}}},
	}
}

func step(t *testing.T, m Model, msgs ...tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, msg := range msgs {
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	return m, cmd
}

func TestNavigationAndShell(t *testing.T) {
	var opened string
	m := New(Options{
		Fetch: func(context.Context) (topology.Snapshot, error) { return sample(), nil },
		Shell: func(id string) *exec.Cmd { opened = id; return exec.Command("true") },
	})
	m, _ = step(t, m, snapMsg{snap: sample()})
	view := m.View()
	for _, want := range []string{"Home", "2/3 online", "macbook (this)", "direct", "20ms"} {
		if !strings.Contains(view, want) {
			t.Fatalf("machines view missing %q:\n%s", want, view)
		}
	}
	// Order: macbook (self), nas, zyr. Down twice lands on zyr.
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown})
	if m.cursor != 2 {
		t.Fatalf("cursor = %d, want clamped to 2", m.cursor)
	}
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || opened != "b" {
		t.Fatalf("enter should open a shell on zyr, opened=%q", opened)
	}
	m.cursor = 1
	if m2, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || !strings.Contains(m2.notice, "nas") {
		t.Fatalf("offline machine must not open a shell: %q", m2.notice)
	}
}

func TestOtherViews(t *testing.T) {
	m, _ := step(t, New(Options{}), snapMsg{snap: sample()}, tea.KeyMsg{Type: tea.KeyTab})
	if v := m.View(); !strings.Contains(v, "macbook 127.0.0.1:8080") || !strings.Contains(v, "zyr 0.0.0.0:8082") {
		t.Fatalf("connections view:\n%s", v)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	if v := m.View(); !strings.Contains(v, "12ms") || !strings.Contains(v, "20ms") {
		t.Fatalf("latency view:\n%s", v)
	}
}
