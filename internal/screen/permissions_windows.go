//go:build windows

package screen

import "runtime"

func platformPermissions() PermissionsResponse {
	return PermissionsResponse{
		Platform:        runtime.GOOS,
		ScreenRecording: true,
		Accessibility:   true,
		CanRequest:      false,
	}
}

func requestPlatformPermission(_ string) error {
	return nil
}
