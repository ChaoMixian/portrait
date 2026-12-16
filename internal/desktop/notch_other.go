//go:build !darwin

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

const notchSupported = false

func cameraHousing() (int, int) { return 0, 0 }

func notchCanvasSupported() bool { return false }

func prepareNotchCanvas(_ application.Window, _, _, _, _ int, _ float64) bool { return false }

func morphNotch(_ application.Window, _, _ bool) bool { return false }

func focusNotchWebView(_ application.Window) {}

func pinNotchFrame(_ application.Window) bool { return false }
