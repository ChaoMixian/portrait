//go:build (linux) && !android && !ios

package screen

import (
	"os"
	"runtime"

	pinput "github.com/planckdotgg/planck/pkg/input"
)

func platformPermissions() PermissionsResponse {
	env := detectLinuxDisplay()
	env.attachGraphicalSession()
	_, dispErr := planckDisplays()
	resp := PermissionsResponse{
		Platform:        runtime.GOOS,
		ScreenRecording: dispErr == nil,
		CanRequest:      false,
	}
	if dispErr != nil {
		resp.ScreenHint = dispErr.Error()
	}
	// Check whether input injection can open without holding a device open.
	if inj, err := pinput.NewInjector(); err == nil {
		_ = inj.Close()
		resp.Accessibility = true
	} else if f, uerr := os.OpenFile("/dev/uinput", os.O_WRONLY, 0); uerr == nil {
		_ = f.Close()
		resp.Accessibility = true
	} else {
		resp.InputHint = err.Error()
	}
	return resp
}

func requestPlatformPermission(_ string) error {
	return nil
}
