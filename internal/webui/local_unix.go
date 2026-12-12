//go:build !windows

package webui

import (
	"os"
	"path/filepath"
	"syscall"
)

// matchSocketOwner lets an elevated daemon (started with sudo / admin prompt
// for TUN) expose its 0600 control socket to the non-root owner of dataDir so
// the user's desktop app and CLI can still connect seamlessly.
func matchSocketOwner(sockPath string) {
	if os.Geteuid() != 0 {
		return
	}
	info, err := os.Stat(filepath.Dir(sockPath))
	if err != nil {
		return
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid == 0 {
		return
	}
	_ = os.Chown(sockPath, int(stat.Uid), int(stat.Gid))
}
