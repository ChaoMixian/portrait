//go:build linux

package desktop

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

func canElevateTUN() bool {
	_, pkErr := exec.LookPath("pkexec")
	_, capErr := findSetcap()
	return pkErr == nil && capErr == nil
}

func findSetcap() (string, error) {
	if p, err := exec.LookPath("setcap"); err == nil {
		return p, nil
	}
	for _, candidate := range []string{"/usr/sbin/setcap", "/sbin/setcap"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("setcap not found")
}

// elevateTUN uses PolicyKit (pkexec) to grant CAP_NET_ADMIN to the Portrait
// binary on Linux desktops, then relaunches the app so the new capability
// takes effect.
func elevateTUN(cfg ElevationConfig) (relaunched bool, err error) {
	exe, err := resolvedExe()
	if err != nil {
		return false, err
	}
	setcapPath, err := findSetcap()
	if err != nil {
		return false, err
	}
	out, runErr := exec.Command("pkexec", setcapPath, "cap_net_admin+ep", exe).CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return false, errors.New(msg)
		}
		return false, runErr
	}
	if cfg.StopEmbedded != nil {
		cfg.StopEmbedded()
	}
	args := []string{"app"}
	if strings.TrimSpace(cfg.DataDir) != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, nil
}
