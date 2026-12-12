//go:build darwin

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func canElevateTUN() bool {
	_, err := exec.LookPath("osascript")
	return err == nil
}

// elevateTUN uses macOS's native administrator authorization dialog
// (osascript with administrator privileges) to start the Portrait background
// daemon with root privileges so utun can be created while keeping portrait.sock
// accessible to the desktop app user.
func elevateTUN(cfg ElevationConfig) (relaunched bool, err error) {
	exe, err := resolvedExe()
	if err != nil {
		return false, err
	}
	if cfg.StopEmbedded != nil {
		cfg.StopEmbedded()
	}
	var args []string
	args = append(args, shellQuote(exe), "up")
	if strings.TrimSpace(cfg.DataDir) != "" {
		args = append(args, "--data-dir", shellQuote(cfg.DataDir))
	}
	if strings.TrimSpace(cfg.UIAddr) != "" {
		args = append(args, "--ui-addr", shellQuote(cfg.UIAddr))
	}
	if strings.TrimSpace(cfg.MeshAddr) != "" {
		args = append(args, "--mesh-addr", shellQuote(cfg.MeshAddr))
	}
	if strings.TrimSpace(cfg.NodeName) != "" {
		args = append(args, "--name", shellQuote(cfg.NodeName))
	}
	logPath := filepath.Join(os.TempDir(), "portrait-elevated.log")
	if strings.TrimSpace(cfg.DataDir) != "" {
		logPath = filepath.Join(cfg.DataDir, "daemon.log")
	}

	// Stop any non-root daemon bound to the same data directory, then launch
	// an elevated daemon detached from the AppleScript shell.
	stopPattern := "portrait.*up"
	if strings.TrimSpace(cfg.DataDir) != "" {
		stopPattern = cfg.DataDir
	}
	shellCmd := fmt.Sprintf(
		`pkill -f %s >/dev/null 2>&1 || true; sleep 1; nohup %s >> %s 2>&1 </dev/null &`,
		shellQuote(stopPattern),
		strings.Join(args, " "),
		shellQuote(logPath),
	)
	script := fmt.Sprintf(`do shell script %q with administrator privileges`, shellCmd)
	out, runErr := exec.Command("osascript", "-e", script).CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") {
			return false, errors.New("已取消管理员授权")
		}
		if msg != "" {
			return false, errors.New(msg)
		}
		return false, runErr
	}
	return false, nil
}
