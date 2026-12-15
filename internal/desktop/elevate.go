package desktop

import (
	"os"
	"path/filepath"

	"portrait/internal/buildinfo"
	"portrait/internal/tunhelper"
)

// ElevationConfig describes the active desktop node so TUN helper installation
// can migrate away from any legacy root daemon while keeping the user's dataDir.
type ElevationConfig struct {
	DataDir           string
	UIAddr            string
	MeshAddr          string
	NodeName          string
	StopEmbedded      func()
	EnsureLocalDaemon func() error
}

func resolvedExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}

func canElevateTUN() bool {
	return tunhelper.Supported() && tunhelper.CanInstallGUI()
}

func canUninstallTUNHelper() bool {
	return tunhelper.Supported() && tunhelper.CanInstallGUI() && tunhelper.StatusInfo().Installed
}

// elevateTUN makes sure the lightweight, dedicated TUN helper system service
// is running (LaunchDaemon on macOS, systemd unit on Linux, Windows Service on
// Windows): it installs one that is missing, and starts one that is stopped.
// The main Portrait process and remote terminals stay unprivileged.
func elevateTUN(cfg ElevationConfig) (relaunched bool, err error) {
	exe, err := resolvedExe()
	if err != nil {
		return false, err
	}
	helper := tunhelper.StatusInfo()
	needsInstall := !helper.Supported || !helper.Installed
	if !needsInstall {
		if helper.Running && helper.Version != buildinfo.Fingerprint() {
			needsInstall = true
		} else if match, err := tunhelper.InstalledPayloadMatches(exe); err == nil && !match {
			needsInstall = true
		}
	}
	if needsInstall {
		if err := tunhelper.InstallGUI(exe, cfg.DataDir); err != nil {
			return false, err
		}
	} else {
		if err := tunhelper.StartGUI(); err != nil {
			return false, err
		}
	}
	if cfg.EnsureLocalDaemon != nil {
		if err := cfg.EnsureLocalDaemon(); err != nil {
			return false, err
		}
	}
	return false, nil
}

// uninstallTUNHelper removes the privileged TUN helper system service cleanly.
func uninstallTUNHelper() error {
	return tunhelper.UninstallGUI()
}
