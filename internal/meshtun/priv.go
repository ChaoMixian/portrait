package meshtun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"portrait/internal/tunhelper"
)

// HasPrivilege reports whether this process can manage a TUN interface either
// directly via OS privileges or through the installed privileged TUN service.
func HasPrivilege() bool {
	return HasDirectPrivilege() || tunhelper.Running()
}

// HelperStatus returns the installation and live status of the platform's
// privileged TUN helper service.
func HelperStatus() tunhelper.Status {
	return tunhelper.StatusInfo()
}

// IsPrivilegeError reports whether err indicates insufficient OS privileges
// (root, CAP_NET_ADMIN, or Windows Administrator) to create or configure TUN.
func IsPrivilegeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	return IsPrivilegeErrorMessage(err.Error())
}

// IsPrivilegeErrorMessage inspects a serialized TUN error string for common
// OS permission failures across macOS, Linux, and Windows.
func IsPrivilegeErrorMessage(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	markers := []string{
		"operation not permitted",
		"permission denied",
		"access is denied",
		"requires elevation",
		"administrator privileges",
		"root or administrator",
		"cap_net_admin",
		"eperm",
		"eacces",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ElevationGuide returns a short platform-specific explanation and copyable
// command to grant Portrait permission to manage the TUN interface.
func ElevationGuide(binaryPath, dataDir string) (hint, command string) {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		if exe, err := os.Executable(); err == nil {
			if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
				bin = resolved
			} else {
				bin = exe
			}
		}
	}
	if bin == "" {
		bin = "portrait"
	}
	switch runtime.GOOS {
	case "darwin":
		return "安装轻量级 TUN 系统服务（仅首次授权一次，主程序与终端仍以普通用户运行，之后开关 TUN 无需密码，随时可卸载）：",
			fmt.Sprintf("sudo %s tun-helper install", shellQuote(bin))
	case "windows":
		return "安装 Portrait TUN 系统服务（仅首次 UAC 授权一次，主程序与终端仍以普通用户运行，之后开关 TUN 无需管理员权限，随时可卸载）：",
			fmt.Sprintf(`Start-Process -Verb RunAs -FilePath "%s" -ArgumentList "tun-helper","install"`, bin)
	default:
		return "安装轻量级 TUN 系统服务（仅首次授权一次，主程序与终端仍以普通用户运行，之后开关 TUN 无需密码，随时可卸载）：",
			fmt.Sprintf("sudo %s tun-helper install", shellQuote(bin))
	}
}

// UninstallGuide returns a copyable CLI command to uninstall the TUN helper service.
func UninstallGuide(binaryPath string) string {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		if exe, err := os.Executable(); err == nil {
			if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
				bin = resolved
			} else {
				bin = exe
			}
		}
	}
	if bin == "" {
		bin = "portrait"
	}
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`Start-Process -Verb RunAs -FilePath "%s" -ArgumentList "tun-helper","uninstall"`, bin)
	}
	return fmt.Sprintf("sudo %s tun-helper uninstall", shellQuote(bin))
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:@", r)) {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
