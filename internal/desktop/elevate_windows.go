//go:build windows

package desktop

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

func canElevateTUN() bool {
	return true
}

// elevateTUN invokes Windows UAC (ShellExecuteW "runas") to relaunch Portrait
// elevated as Administrator so Wintun can create the virtual adapter.
func elevateTUN(cfg ElevationConfig) (relaunched bool, err error) {
	exe, err := resolvedExe()
	if err != nil {
		return false, err
	}
	if cfg.StopEmbedded != nil {
		cfg.StopEmbedded()
	}
	params := "app"
	if strings.TrimSpace(cfg.DataDir) != "" {
		params = fmt.Sprintf(`app --data-dir "%s"`, strings.ReplaceAll(cfg.DataDir, `"`, `\"`))
	}
	verbPtr, _ := syscall.UTF16PtrFromString("runas")
	exePtr, _ := syscall.UTF16PtrFromString(exe)
	paramsPtr, _ := syscall.UTF16PtrFromString(params)
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		0,
		1, // SW_SHOWNORMAL
	)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return false, callErr
		}
		return false, fmt.Errorf("UAC elevation failed (code %d)", ret)
	}
	return true, nil
}
