//go:build !windows

package meshtun

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const linuxCapNetAdminBit = 12

// HasDirectPrivilege reports whether the current process directly holds root
// or Linux CAP_NET_ADMIN privileges.
func HasDirectPrivilege() bool {
	if os.Geteuid() == 0 {
		return true
	}
	if runtime.GOOS != "linux" {
		return false
	}
	file, err := os.Open("/proc/self/status")
	if err != nil {
		return false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "CapEff:") {
			continue
		}
		hexVal := strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
		mask, err := strconv.ParseUint(hexVal, 16, 64)
		if err != nil {
			return false
		}
		return (mask & (1 << linuxCapNetAdminBit)) != 0
	}
	return false
}

// RunningAsRoot reports whether the current process is running with UID 0.
func RunningAsRoot() bool {
	return os.Geteuid() == 0
}
