//go:build !windows && !android && !ios

package term

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

func loginShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/bin/sh"
}

func inHome(cmd *exec.Cmd) *exec.Cmd {
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

// shellCommand runs command through the login shell, like sshd does.
func shellCommand(command string) *exec.Cmd {
	return inHome(exec.Command(loginShell(), "-lc", command))
}

func startPTY(req Request) (*session, error) {
	cmd := inHome(exec.Command(loginShell(), "-l"))
	if req.Command != "" {
		cmd = shellCommand(req.Command)
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	size := &pty.Winsize{Cols: orDefault(req.Cols, 80), Rows: orDefault(req.Rows, 24)}
	f, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, err
	}
	return &session{
		stdin:   f,
		stdout:  f,
		eof:     func() { _, _ = f.Write([]byte{4}) },
		closeIO: func() { _ = f.Close() },
		resize: func(cols, rows uint16) error {
			return pty.Setsize(f, &pty.Winsize{Cols: orDefault(cols, 80), Rows: orDefault(rows, 24)})
		},
		wait: func() int { return waitExit(cmd) },
	}, nil
}

func orDefault(v, def uint16) uint16 {
	if v == 0 {
		return def
	}
	return v
}
