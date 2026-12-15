package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"portrait/internal/buildinfo"
	"portrait/internal/tunhelper"
)

func runTUNHelper(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: portrait tun-helper <serve|install|start|uninstall|status>")
	}
	switch args[0] {
	case "serve":
		fs := flag.NewFlagSet("tun-helper serve", flag.ContinueOnError)
		sock := fs.String("socket", tunhelper.DefaultSocketPath(), "helper IPC socket path")
		allowedUID := fs.Int("allowed-uid", -1, "authorized non-root UID allowed to request TUN devices")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return tunhelper.ServeDefault(ctx, *sock, *allowedUID, buildinfo.Fingerprint())

	case "install":
		fs := flag.NewFlagSet("tun-helper install", flag.ContinueOnError)
		dataDir := fs.String("data-dir", defaultDataDir(), "Portrait data directory")
		userSID := fs.String("user-sid", "", "Windows user SID granted access to helper runtime metadata")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			exe = resolved
		}
		if err := tunhelper.InstallDirect(exe, strings.TrimSpace(*dataDir), strings.TrimSpace(*userSID)); err != nil {
			return err
		}
		st := tunhelper.StatusInfo()
		fmt.Printf("TUN helper installed and running (%s)\n", st.ServiceName)
		return nil

	case "start":
		fs := flag.NewFlagSet("tun-helper start", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := tunhelper.StartDirect(); err != nil {
			return err
		}
		st := tunhelper.StatusInfo()
		fmt.Printf("TUN helper started and running (%s)\n", st.ServiceName)
		return nil

	case "uninstall":
		fs := flag.NewFlagSet("tun-helper uninstall", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := tunhelper.UninstallDirect(); err != nil {
			return err
		}
		fmt.Println("TUN helper uninstalled")
		return nil

	case "status":
		fs := flag.NewFlagSet("tun-helper status", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		st := tunhelper.StatusInfo()
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		fmt.Printf("Supported: %v\nInstalled: %v\nRunning:   %v\n", st.Supported, st.Installed, st.Running)
		if st.ServiceName != "" {
			fmt.Printf("Service:   %s\n", st.ServiceName)
		}
		if st.SocketPath != "" {
			fmt.Printf("Socket:    %s\n", st.SocketPath)
		}
		if st.Running {
			fmt.Printf("Sessions:  %d\n", st.ActiveSessions)
		}
		return nil

	default:
		return fmt.Errorf("unknown tun-helper command %q (expected serve, install, uninstall, or status)", args[0])
	}
}
