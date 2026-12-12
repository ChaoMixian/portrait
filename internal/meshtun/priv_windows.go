//go:build windows

package meshtun

import "golang.org/x/sys/windows"

// HasPrivilege reports whether the current process is running elevated as a
// Windows Administrator (required to create a Wintun adapter).
func HasPrivilege() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
