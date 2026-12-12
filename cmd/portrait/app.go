package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"portrait/internal/app"
	"portrait/internal/cli"
	"portrait/internal/desktop"
)

func runApp(args []string) error {
	fs, opts, advertise := newCommonFlags("app")
	width := fs.Int("width", 1280, "initial window width")
	height := fs.Int("height", 840, "initial window height")
	hidden := fs.Bool("hidden", false, "start hidden in the system tray")
	fs.StringVar(&opts.UIPassword, "ui-password", "", "initial WebUI password if starting a local node")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if opts.UIPassword == "" {
		opts.UIPassword = strings.TrimSpace(os.Getenv("PORTRAIT_UI_PASSWORD"))
	}
	finalizeFlagOptions(fs, opts, advertise)

	sockPath := app.SocketPath(opts.DataDir)
	client := cli.New(sockPath)

	var embedded *app.App
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	_, probeErr := client.Snapshot(probeCtx)
	probeCancel()
	if probeErr != nil {
		var info *app.StartInfo
		var startErr error
		embedded, info, startErr = app.Start(context.Background(), *opts)
		if startErr != nil {
			return startErr
		}
		printBanner(info)
	}

	bridge, err := desktop.NewBridge(sockPath)
	if err != nil {
		if embedded != nil {
			_ = embedded.Close()
		}
		return err
	}

	statusSummary := func() string {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		snap, err := client.Snapshot(ctx)
		if err != nil {
			return "Portrait (connecting...)"
		}
		online := 0
		selfName := ""
		selfIP := ""
		for _, node := range snap.Nodes {
			if tel, ok := snap.Telemetry[node.ID]; ok && tel.Online {
				online++
			} else if node.ID == snap.SelfID {
				online++
			}
			if node.ID == snap.SelfID {
				selfName = node.Name
				selfIP = node.MeshIP
			}
		}
		netName := strings.TrimSpace(snap.Config.NetworkName)
		if netName == "" {
			netName = "Portrait"
		}
		parts := []string{netName, fmt.Sprintf("%d/%d online", online, len(snap.Nodes))}
		if selfName != "" && selfIP != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", selfName, selfIP))
		} else if selfIP != "" {
			parts = append(parts, selfIP)
		}
		return strings.Join(parts, " · ")
	}

	shutdown := func() {
		_ = bridge.Close()
		if embedded != nil {
			_ = embedded.Close()
		}
	}

	return desktop.Run(desktop.Options{
		Title:         "Portrait",
		URL:           bridge.LaunchURL(),
		StatusLabel:   statusSummary(),
		Width:         *width,
		Height:        *height,
		StartHidden:   *hidden,
		RefreshStatus: statusSummary,
		OnShutdown:    shutdown,
	})
}
