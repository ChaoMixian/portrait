package meshtun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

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
	dirFlag := ""
	if strings.TrimSpace(dataDir) != "" {
		dirFlag = " --data-dir " + shellQuote(dataDir)
	}
	switch runtime.GOOS {
	case "darwin":
		return "macOS 创建 utun 虚拟网卡需要 root 权限。请用 sudo 启动后台节点，桌面端会自动免密附着：",
			fmt.Sprintf("sudo %s up%s", shellQuote(bin), dirFlag)
	case "windows":
		return "Windows 创建 Wintun 虚拟网卡需要管理员权限。请右键以「管理员身份运行」Portrait，或在管理员 PowerShell 中执行：",
			fmt.Sprintf(`Start-Process -Verb RunAs -FilePath "%s" -ArgumentList "app"`, bin)
	default:
		return "Linux 创建 TUN 网卡需要 CAP_NET_ADMIN 权限（注意不要放在 nosuid 的 /tmp 目录）。请授予能力后重新开启：",
			fmt.Sprintf("sudo setcap cap_net_admin+ep %s", shellQuote(bin))
	}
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
