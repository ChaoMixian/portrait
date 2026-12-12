//go:build windows

package meshtun

import "golang.org/x/sys/windows"

// HasDirectPrivilege reports whether the current process is running elevated
// as a Windows Administrator.
func HasDirectPrivilege() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// RunningAsRoot always returns false on Windows.
func RunningAsRoot() bool { return false }
