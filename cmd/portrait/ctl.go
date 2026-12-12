package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/term"

	"portrait/internal/app"
	"portrait/internal/cli"
)

func localClient(name string, args []string, extra ...func(*flag.FlagSet)) (*flag.FlagSet, *cli.Client, *bool, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "data directory of the running node")
	asJSON := fs.Bool("json", false, "print machine-readable JSON")
	for _, add := range extra {
		add(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, nil, nil, err
	}
	return fs, cli.New(app.SocketPath(*dataDir)), asJSON, nil
}

func runStatus(args []string) error {
	_, client, asJSON, err := localClient("status", args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, err := client.Snapshot(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snap)
	}
	cli.WriteStatus(os.Stdout, snap)
	return nil
}

func runNodes(args []string) error {
	_, client, asJSON, err := localClient("ls", args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, err := client.Snapshot(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(snap.Nodes)
	}
	cli.WriteNodes(os.Stdout, snap)
	return nil
}

// exitCode makes the process exit with a remote command's status.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("remote command exited with code %d", int(e)) }

// runSSH implements `portrait ssh [-t] <machine> [command...]`, with ssh's
// conventions:
//   - no command, terminal stdin: interactive shell.
//   - command given: run it without a terminal (byte-exact stdin/stdout/
//     stderr) and exit with its status; -t forces a terminal (e.g. for top).
//   - no command, piped stdin: run stdin as a script.
func runSSH(args []string) error {
	var target string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		target, args = args[0], args[1:]
	}
	var forceTTY bool
	fs, client, _, err := localClient("ssh", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&forceTTY, "t", false, "allocate a terminal for the command")
	})
	if err != nil {
		return err
	}
	rest := fs.Args()
	if target == "" && len(rest) > 0 {
		target, rest = rest[0], rest[1:]
	}
	command := strings.Join(rest, " ")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	snap, err := client.Snapshot(ctx)
	cancel()
	if err != nil {
		return err
	}
	node, err := cli.ResolveNode(snap, target)
	if err != nil {
		return err
	}

	fd := int(os.Stdin.Fd())
	stdinTTY := term.IsTerminal(fd)
	opts := cli.ShellOptions{Cols: 80, Rows: 24, Command: command}
	if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		opts.Cols, opts.Rows = w, h
	}
	forwardStdin := true
	switch {
	case command == "" && stdinTTY:
		path := cli.PathTo(snap, node.ID)
		fmt.Fprintf(os.Stderr, "Connecting to %s (%s, %s)...\n", node.Name, path, path.Latency())
	case command == "":
		script, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(script)) == "" {
			return errors.New("no command given and stdin is empty")
		}
		opts.Command, opts.Pipe, forwardStdin = string(script), true, false
	default:
		opts.Pipe = !forceTTY
	}
	rawTerminal := stdinTTY && !opts.Pipe

	conn, err := client.Shell(context.Background(), node.ID, opts)
	if err != nil {
		return err
	}
	defer conn.Close()

	var writeMu sync.Mutex
	send := func(kind int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(kind, data)
	}
	if rawTerminal {
		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}
		defer term.Restore(fd, old)
		stop := watchResize(fd, func(w, h int) {
			msg, _ := json.Marshal(map[string]any{"type": "resize", "cols": w, "rows": h})
			_ = send(websocket.TextMessage, msg)
		})
		defer stop()
	}
	eof := []byte(`{"type":"eof"}`)
	if !forwardStdin {
		_ = send(websocket.TextMessage, eof)
	} else {
		go func() {
			buf := make([]byte, 32*1024)
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 && send(websocket.BinaryMessage, buf[:n]) != nil {
					return
				}
				if err != nil {
					if !rawTerminal {
						_ = send(websocket.TextMessage, eof)
					}
					return
				}
			}
		}()
	}
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			var closeErr *websocket.CloseError
			if errors.As(err, &closeErr) && closeErr.Code == websocket.CloseNormalClosure {
				var code int
				if _, scanErr := fmt.Sscanf(closeErr.Text, "exited %d", &code); scanErr == nil && code != 0 {
					return exitCode(code)
				}
				return nil
			}
			if errors.As(err, &closeErr) && closeErr.Text != "" {
				return fmt.Errorf("%s: %s", node.Name, closeErr.Text)
			}
			return fmt.Errorf("%s: connection lost", node.Name)
		}
		if kind != websocket.BinaryMessage || len(data) == 0 {
			continue
		}
		if !opts.Pipe {
			_, _ = os.Stdout.Write(data)
		} else if data[0] == 2 {
			_, _ = os.Stderr.Write(data[1:])
		} else {
			_, _ = os.Stdout.Write(data[1:])
		}
	}
}
