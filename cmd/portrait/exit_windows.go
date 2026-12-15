//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// exitProcess ends Portrait without ExitProcess's DLL detach pass. WebView2,
// COM and GPU driver detach routines can wait on a thread that has already
// ended, leaving the process with one background thread and no window.
// TerminateProcess skips those detaches; the kernel releases every handle.
func exitProcess(code int) {
	_ = windows.TerminateProcess(windows.CurrentProcess(), uint32(code))
	os.Exit(code) // not reached
}
