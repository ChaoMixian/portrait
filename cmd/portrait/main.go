package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"portrait/internal/app"
	"portrait/internal/buildinfo"
)

var (
	version = buildinfo.Version
	build   = buildinfo.Build
	commit  = buildinfo.Commit
)

func main() {
	args := filterLauncherArgs(os.Args[1:])
	if len(args) == 0 {
		opened, err := openDesktopDetached()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			exitProcess(1)
		}
		if opened {
			exitProcess(0)
		}
	}
	if len(args) == 0 || (launchedAsAppBundle() && strings.HasPrefix(args[0], "-") && args[0] != "-h" && args[0] != "--help" && args[0] != "-v" && args[0] != "--version") {
		if err := runApp(args); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			exitProcess(1)
		}
		exitProcess(0)
	}
	var err error
	switch args[0] {
	case "up":
		err = runUp(args[1:])
	case "join":
		err = runJoin(args[1:])
	case "token":
		err = runToken(args[1:])
	case "passwd", "password":
		err = runPasswd(args[1:])
	case "status":
		err = runStatus(args[1:])
	case "ls", "nodes":
		err = runNodes(args[1:])
	case "tui":
		err = runTUI(args[1:])
	case "app":
		err = runApp(args[1:])
	case "tun-helper":
		err = runTUNHelper(args[1:])
	case "ssh", "shell":
		err = runSSH(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("portrait %s (build %s, commit %s)\n", version, build, commit)
		exitProcess(0)
	case "help", "-h", "--help":
		usage()
		exitProcess(0)
	default:
		err = fmt.Errorf("unknown command %q", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		exitProcess(0)
	}
	var code exitCode
	if errors.As(err, &code) {
		exitProcess(int(code))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		exitProcess(1)
	}
	exitProcess(0)
}

func filterLauncherArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.HasPrefix(arg, "-psn_") {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func launchedAsAppBundle() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.Contains(filepath.ToSlash(exe), ".app/Contents/MacOS/")
}

func usage() {
	fmt.Fprintf(os.Stderr, `Portrait - secure mesh networking

Usage:
  portrait up [flags]            Create or start the network on this machine
  portrait join <token> [flags]  Join an existing network
  portrait join [flags] <token>  Join an existing network
  portrait status [--json]       Show this machine and the network
  portrait ls [--json]           List machines with path and latency
  portrait tui                   Terminal UI: machines, connections, latency; enter opens a shell
	  portrait app [flags]           Desktop GUI app with system tray (attaches to local node or starts one)
	  portrait tun-helper <install|start|uninstall|status>
	                                 Manage the lightweight privileged TUN service (keeps main app unprivileged)
  portrait ssh [-t] <machine> [cmd]
                                 Open a shell, or run cmd, on any machine (name, ID
                                 prefix or mesh IP); piped stdin runs as a script
  portrait token [--data-dir DIR] [--advertise HOST:PORT]
  portrait passwd [--data-dir DIR] [--password NEW]
  portrait version

Environment:
  PORTRAIT_DATA_DIR      Default data directory
  PORTRAIT_UI_PASSWORD   Initial WebUI password for "up"
`)
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

func defaultDataDir() string {
	if dir := strings.TrimSpace(os.Getenv("PORTRAIT_DATA_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".portrait"
	}
	return filepath.Join(home, ".portrait")
}

func newCommonFlags(name string) (*flag.FlagSet, *app.Options, *stringListFlag) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	opts := &app.Options{}
	advertise := &stringListFlag{}
	fs.StringVar(&opts.DataDir, "data-dir", defaultDataDir(), "data directory")
	fs.StringVar(&opts.NodeName, "name", "", "node display name")
	fs.StringVar(&opts.UIAddr, "ui-addr", app.DefaultUIAddr, "WebUI listen address (off disables TCP)")
	fs.StringVar(&opts.MeshAddr, "mesh-addr", app.DefaultMeshAddr, "mesh listen address")
	fs.Var(advertise, "advertise", "public mesh address (host or host:port), repeatable")
	fs.BoolVar(&opts.IsNAT, "nat", false, "force NAT mode (auto-detected by default)")
	fs.StringVar(&opts.NetworkName, "network-name", "", "network display name")
	fs.StringVar(&opts.MeshCIDR, "mesh-cidr", "", "mesh IPv4 CIDR (default 100.64.0.0/10)")
	fs.BoolVar(&opts.DisableTUN, "no-tun", false, "do not create the mesh TUN interface")
	fs.StringVar(&opts.TUNName, "tun-name", "", "mesh TUN interface name")
	fs.BoolVar(&opts.DisableShell, "no-shell", false, "refuse remote terminal sessions on this node")
	return fs, opts, advertise
}

func finalizeFlagOptions(fs *flag.FlagSet, opts *app.Options, advertise *stringListFlag) {
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	if !visited["ui-addr"] {
		opts.UIAddr = ""
	}
	if !visited["mesh-addr"] {
		opts.MeshAddr = ""
	}
	if visited["advertise"] {
		opts.Advertise = *advertise
	} else {
		opts.Advertise = nil
	}
	if visited["nat"] {
		opts.SetNAT = true
	}
}

func runUp(args []string) error {
	fs, opts, advertise := newCommonFlags("up")
	fs.StringVar(&opts.UIPassword, "ui-password", os.Getenv("PORTRAIT_UI_PASSWORD"), "initial WebUI password")
	if err := fs.Parse(args); err != nil {
		return err
	}
	finalizeFlagOptions(fs, opts, advertise)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	node, info, err := app.Start(ctx, *opts)
	if err != nil {
		return err
	}
	printBanner(info)
	<-ctx.Done()
	fmt.Println("\nShutting down...")
	return node.Close()
}

func runJoin(args []string) error {
	token, flagArgs, err := splitJoinArgs(args)
	if err != nil {
		return err
	}
	fs, opts, advertise := newCommonFlags("join")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	finalizeFlagOptions(fs, opts, advertise)
	opts.JoinToken = token

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	node, info, err := app.Start(ctx, *opts)
	if err != nil {
		return err
	}
	printBanner(info)
	<-ctx.Done()
	fmt.Println("\nShutting down...")
	return node.Close()
}

func runToken(args []string) error {
	fs := flag.NewFlagSet("token", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "data directory")
	advertise := fs.String("advertise", "", "public mesh address (host or host:port)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	token, seeds, err := app.BuildInviteToken(*dataDir, *advertise)
	if err != nil {
		return err
	}
	fmt.Println(token)
	fmt.Println()
	fmt.Printf("Join command: portrait join %s\n", token)
	if len(seeds) > 0 {
		fmt.Printf("Seeds: %s\n", strings.Join(seeds, ", "))
	}
	return nil
}

func runPasswd(args []string) error {
	fs := flag.NewFlagSet("passwd", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "data directory")
	password := fs.String("password", "", "new password")
	if err := fs.Parse(args); err != nil {
		return err
	}
	newPassword := *password
	if newPassword == "" {
		reader := bufio.NewReader(os.Stdin)
		fmt.Fprint(os.Stderr, "New password: ")
		first, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(first) == "" {
			return err
		}
		newPassword = strings.TrimSpace(first)
		fmt.Fprint(os.Stderr, "Confirm password: ")
		second, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(second) == "" {
			return err
		}
		if newPassword != strings.TrimSpace(second) {
			return errors.New("passwords do not match")
		}
	}
	if strings.TrimSpace(newPassword) == "" {
		return errors.New("password cannot be empty")
	}
	if err := app.ResetPassword(*dataDir, newPassword); err != nil {
		return err
	}
	fmt.Println("WebUI password updated.")
	return nil
}

func splitJoinArgs(args []string) (string, []string, error) {
	valueFlags := map[string]bool{
		"name":         true,
		"data-dir":     true,
		"ui-addr":      true,
		"mesh-addr":    true,
		"tun-name":     true,
		"advertise":    true,
		"network-name": true,
	}
	boolFlags := map[string]bool{
		"nat":    true,
		"no-tun": true,
		"h":      true,
		"help":   true,
	}
	token := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			for _, remaining := range args[i+1:] {
				if token == "" {
					token = remaining
				} else {
					rest = append(rest, remaining)
				}
			}
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			rest = append(rest, arg)
			name := strings.TrimLeft(arg, "-")
			if strings.Contains(name, "=") {
				continue
			}
			if boolFlags[name] {
				continue
			}
			if valueFlags[name] && i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
			continue
		}
		if token == "" {
			token = arg
		} else {
			rest = append(rest, arg)
		}
	}
	if strings.TrimSpace(token) == "" {
		return "", nil, errors.New("join token required (usage: portrait join <token> [flags])")
	}
	return token, rest, nil
}

func printBanner(info *app.StartInfo) {
	fmt.Println("Portrait is running")
	fmt.Println()
	fmt.Printf("  Node ID:     %s\n", info.NodeID)
	fmt.Printf("  Node name:   %s\n", info.NodeName)
	if info.NetworkName != "" {
		switch {
		case info.NetworkCreated:
			fmt.Printf("  Network:     %s (created)\n", info.NetworkName)
		case info.NetworkJoined:
			fmt.Printf("  Network:     %s (joined)\n", info.NetworkName)
		default:
			fmt.Printf("  Network:     %s\n", info.NetworkName)
		}
	}
	if info.UIAddr == "" {
		fmt.Printf("  WebUI:       disabled\n")
	} else {
		fmt.Printf("  WebUI:       http://%s\n", displayHost(info.UIAddr))
	}
	fmt.Printf("  Mesh IP:     %s\n", info.MeshIP)
	fmt.Printf("  Mesh listen: %s\n", info.MeshAddr)
	switch {
	case info.TUNDevice != "":
		fmt.Printf("  TUN:         %s\n", info.TUNDevice)
	case info.TUNError != "":
		fmt.Printf("  TUN:         unavailable (%s)\n", info.TUNError)
	}
	if info.InitialPassword != "" {
		fmt.Printf("  Initial password: %s\n", info.InitialPassword)
	}
	if info.InviteToken != "" {
		fmt.Println()
		fmt.Printf("  Join command: portrait join %s\n", info.InviteToken)
	}
	fmt.Println()
	fmt.Println("Press Ctrl+C to stop.")
}

func displayHost(addr string) string {
	host, port, err := splitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return host + ":" + port
}

func splitHostPort(addr string) (string, string, error) {
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return addr, "", nil
	}
	host := addr[:idx]
	port := addr[idx+1:]
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	return host, port, nil
}
