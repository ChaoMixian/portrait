//go:build android || ios

package term

import "os/exec"

func startPTY(Request) (*session, error) { return nil, ErrDisabled }

// Handler rejects mobile hosting before either PTY or pipe execution.
func shellCommand(string) *exec.Cmd { return exec.Command("/portrait-shell-unavailable") }
