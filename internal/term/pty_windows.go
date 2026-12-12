//go:build windows

package term

import (
	"errors"
	"os"
	"os/exec"
)

// shellCommand runs command through cmd.exe; pipe mode works on Windows.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd.exe", "/C", command)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

func startPTY(Request) (*session, error) {
	return nil, errors.New("interactive terminals are not supported on Windows yet")
}
