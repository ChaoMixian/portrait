package main

import (
	"context"
	"os"
	"os/exec"
	"time"

	"portrait/internal/topology"
	"portrait/internal/tui"
)

func runTUI(args []string) error {
	fs, client, _, err := localClient("tui", args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = client.Snapshot(ctx)
	cancel()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	dataDir := fs.Lookup("data-dir").Value.String()
	return tui.Run(tui.Options{
		Fetch: func(ctx context.Context) (topology.Snapshot, error) { return client.Snapshot(ctx) },
		Shell: func(nodeID string) *exec.Cmd {
			cmd := exec.Command(self, "ssh", nodeID, "--data-dir", dataDir)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			return cmd
		},
	})
}
