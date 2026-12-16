//go:build !windows

package app

import (
	"context"
	"io"
	"testing"
	"time"

	"portrait/internal/plugin"
	"portrait/internal/term"
)

func TestShellPolicyTracksAndEndsSessions(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node, info, err := Start(ctx, Options{
		DataDir:    t.TempDir(),
		NodeName:   "solo",
		UIAddr:     "127.0.0.1:0",
		MeshAddr:   "127.0.0.1:0",
		UIPassword: "solo-secret",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer node.Close()

	shell, err := node.OpenTerminal(ctx, info.NodeID, term.Request{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	defer shell.Close()
	waitFor(t, func() bool {
		sessions := node.shellSessions()
		return len(sessions) == 1 && sessions[0].FromNodeID == info.NodeID
	}, "session to be tracked with its origin")

	self, _ := node.crdt.GetNode(info.NodeID)
	self.ShellDisabled = true
	if _, err := node.PutNode(self); err != nil {
		t.Fatalf("PutNode: %v", err)
	}
	_ = shell.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, shell); err != nil {
		t.Fatalf("live session should end cleanly when shells are disabled: %v", err)
	}
	waitFor(t, func() bool { return len(node.shellSessions()) == 0 }, "session to be released")
	if _, err := node.OpenTerminal(ctx, info.NodeID, term.Request{}); err == nil || err.Error() != term.ErrDisabled.Error() {
		t.Fatalf("new session after disabling = %v, want %v", err, term.ErrDisabled)
	}
	if services := node.localServices(); len(services) != 1 || services[0] != plugin.ServiceName {
		t.Fatalf("disabled shell must retain only the independent plugin service, got %v", services)
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
