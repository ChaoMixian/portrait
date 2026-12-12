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

// HasPrivilege reports whether the current process can create and configure a
// TUN interface without further elevation.
func HasPrivilege() bool {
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
