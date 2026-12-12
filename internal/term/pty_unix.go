//go:build !windows

package term

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

func start(req Request) (*session, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		for _, candidate := range []string{"/bin/zsh", "/bin/bash"} {
			if _, err := os.Stat(candidate); err == nil {
				shell = candidate
				break
			}
		}
	}
	cmd := exec.Command(shell, "-l")
	if req.Command != "" {
		cmd = exec.Command(shell, "-lc", req.Command)
	}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	size := &pty.Winsize{Cols: orDefault(req.Cols, 80), Rows: orDefault(req.Rows, 24)}
	f, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, err
	}
	return &session{
		pty: f,
		resize: func(cols, rows uint16) error {
			return pty.Setsize(f, &pty.Winsize{Cols: orDefault(cols, 80), Rows: orDefault(rows, 24)})
		},
		wait: func() int {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			if cmd.ProcessState == nil {
				return -1
			}
			return cmd.ProcessState.ExitCode()
		},
	}, nil
}

func orDefault(v, def uint16) uint16 {
	if v == 0 {
		return def
	}
	return v
}
