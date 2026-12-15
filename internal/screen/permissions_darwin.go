//go:build (darwin) && !android && !ios

package screen

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

var (
	permOnce                   sync.Once
	cgRequestScreenCapture     func() bool
	axIsProcessTrusted         func() bool
	axIsProcessTrustedWithOpts func(options uintptr) bool
	axTrustedCheckOptionPrompt uintptr
)

func initPermAPIs() {
	permOnce.Do(func() {
		if HasSym(CoreGraphics, "CGRequestScreenCaptureAccess") {
			Register(&cgRequestScreenCapture, CoreGraphics, "CGRequestScreenCaptureAccess")
		}
		if as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			if HasSym(as, "AXIsProcessTrusted") {
				Register(&axIsProcessTrusted, as, "AXIsProcessTrusted")
			}
			if HasSym(as, "AXIsProcessTrustedWithOptions") {
				Register(&axIsProcessTrustedWithOpts, as, "AXIsProcessTrustedWithOptions")
			}
			if HasSym(as, "kAXTrustedCheckOptionPrompt") {
				axTrustedCheckOptionPrompt = Const(as, "kAXTrustedCheckOptionPrompt")
			}
		}
	})
}

func platformPermissions() PermissionsResponse {
	initPermAPIs()
	axOK := false
	if axIsProcessTrusted != nil {
		axOK = axIsProcessTrusted()
	}
	return PermissionsResponse{
		Platform:        runtime.GOOS,
		ScreenRecording: sckAllowed(),
		Accessibility:   axOK,
		CanRequest:      true,
	}
}

func requestPlatformPermission(kind string) error {
	initPermAPIs()
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "screen", "screen_recording", "screenrecording":
		if cgRequestScreenCapture != nil {
			_ = cgRequestScreenCapture()
		}
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
		return nil
	case "accessibility", "input":
		if axIsProcessTrustedWithOpts != nil && axTrustedCheckOptionPrompt != 0 {
			opts := Dict(axTrustedCheckOptionPrompt, KCFBooleanTrue)
			_ = axIsProcessTrustedWithOpts(opts)
			CFRelease(opts)
		}
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Start()
		return nil
	default:
		return errors.New("screen: unknown permission target")
	}
}
