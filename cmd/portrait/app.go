package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"portrait/internal/app"
	"portrait/internal/cli"
	"portrait/internal/desktop"
	"portrait/internal/i18n"
	"portrait/internal/topology"
)

func runApp(args []string) error {
	fs, opts, advertise := newCommonFlags("app")
	width := fs.Int("width", 1280, "initial window width")
	height := fs.Int("height", 840, "initial window height")
	hidden := fs.Bool("hidden", false, "start hidden in the system tray")
	attachOnly := fs.Bool("attach", false, "attach to a running local node; never start one")
	bridgeAddr := fs.String("bridge-addr", "", "loopback address for the desktop bridge (default: random)")
	uiURL := fs.String("ui-url", "", "loopback page URL to load in the desktop window")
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
	devURL, err := parseLoopbackURL(*uiURL)
	if err != nil {
		return err
	}
	if err := validateLoopbackAddr(*bridgeAddr); err != nil {
		return err
	}
	finalizeFlagOptions(fs, opts, advertise)

	sockPath := app.SocketPath(opts.DataDir)
	client := cli.New(sockPath)

	var embedded *app.App
	var embeddedMu sync.Mutex
	browserURL := ""
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	_, probeErr := client.Snapshot(probeCtx)
	probeCancel()
	if probeErr != nil {
		if *attachOnly {
			return fmt.Errorf("no local Portrait node at %s: %w", sockPath, probeErr)
		}
		var info *app.StartInfo
		var startErr error
		embedded, info, startErr = app.Start(context.Background(), *opts)
		if startErr != nil {
			return startErr
		}
		printBanner(info)
		if info.UIAddr != "" {
			browserURL = "http://" + info.UIAddr
		}
	} else if opts.UIAddr != "" && !app.UIListenerDisabled(opts.UIAddr) {
		browserURL = "http://" + opts.UIAddr
	}

	stopEmbedded := func() {
		embeddedMu.Lock()
		defer embeddedMu.Unlock()
		if embedded != nil {
			_ = embedded.Close()
			embedded = nil
		}
	}

	// ensureLocalDaemon guarantees an unprivileged local Portrait node is
	// serving portrait.sock (e.g. after migrating off a legacy root daemon).
	ensureLocalDaemon := func() error {
		pCtx, pCancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		_, err := client.Snapshot(pCtx)
		pCancel()
		if err == nil {
			return nil
		}
		if *attachOnly {
			return fmt.Errorf("no local Portrait node at %s", sockPath)
		}
		embeddedMu.Lock()
		defer embeddedMu.Unlock()
		if embedded != nil {
			return nil
		}
		started, info, startErr := app.Start(context.Background(), *opts)
		if startErr != nil {
			return startErr
		}
		embedded = started
		printBanner(info)
		return nil
	}

	bridgeOpts := desktop.BridgeOptions{Addr: *bridgeAddr}
	if devURL != nil {
		bridgeOpts.AllowedOrigins = []string{devURL.Scheme + "://" + devURL.Host}
		bridgeOpts.AllowBootstrapReplay = true
	}
	bridge, err := desktop.NewBridgeWithOptions(sockPath, bridgeOpts)
	if err != nil {
		if embedded != nil {
			_ = embedded.Close()
		}
		return err
	}
	launchURL := bridge.LaunchURL()
	pageURL := bridge.BaseURL()
	if devURL != nil {
		launchURL = bridge.LaunchURLFor(devURL.String())
		browserURL = launchURL
		pageURL = devURL.Scheme + "://" + devURL.Host
	}

	desktopStatus := func() desktop.Status {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		snap, err := client.Snapshot(ctx)
		if err != nil {
			return desktop.Status{Label: i18n.T("status.connecting")}
		}
		online := 0
		selfName := ""
		selfIP := ""
		nodes := make([]desktop.NodeStatus, 0, len(snap.Nodes))
		for _, node := range snap.Nodes {
			tel, ok := snap.Telemetry[node.ID]
			isOnline := (ok && tel.Online) || node.ID == snap.SelfID
			if isOnline {
				online++
			}
			nodes = append(nodes, desktop.NodeStatus{
				ID:     node.ID,
				Name:   node.Name,
				MeshIP: node.MeshIP,
				Online: isOnline,
				Self:   node.ID == snap.SelfID,
			})
			if node.ID == snap.SelfID {
				selfName = node.Name
				selfIP = node.MeshIP
			}
		}
		netName := strings.TrimSpace(snap.Config.NetworkName)
		if netName == "" {
			netName = "Portrait"
		}
		parts := []string{netName, i18n.T("status.online", online, len(snap.Nodes))}
		if selfName != "" && selfIP != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", selfName, selfIP))
		} else if selfIP != "" {
			parts = append(parts, selfIP)
		}
		return desktop.Status{Label: strings.Join(parts, " · "), Reachable: true, Nodes: nodes}
	}

	getTUNState := func() (topology.TUNState, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return client.TUNState(ctx)
	}
	setTUNEnabled := func(enabled bool) (topology.TUNState, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return client.SetTUNEnabled(ctx, enabled)
	}
	autostartArgs := []string{"app", "--hidden"}
	if strings.TrimSpace(opts.DataDir) != "" {
		autostartArgs = append(autostartArgs, "--data-dir", opts.DataDir)
	}

	shutdown := func() {
		_ = bridge.Close()
		stopEmbedded()
	}

	return desktop.Run(desktop.Options{
		Title:         "Portrait",
		URL:           launchURL,
		PageURL:       pageURL,
		BrowserURL:    browserURL,
		DataDir:       opts.DataDir,
		AutostartArgs: autostartArgs,
		StatusLabel:   desktopStatus().Label,
		Width:         *width,
		Height:        *height,
		StartHidden:   *hidden,
		Bridge:        bridge,
		Elevation: desktop.ElevationConfig{
			DataDir:           opts.DataDir,
			UIAddr:            opts.UIAddr,
			MeshAddr:          opts.MeshAddr,
			NodeName:          opts.NodeName,
			StopEmbedded:      stopEmbedded,
			EnsureLocalDaemon: ensureLocalDaemon,
		},
		Status:        desktopStatus,
		GetTUNState:   getTUNState,
		SetTUNEnabled: setTUNEnabled,
		OnShutdown:    shutdown,
	})
}
