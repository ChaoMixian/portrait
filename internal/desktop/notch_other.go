//go:build !darwin

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

const notchSupported = false

func cameraHousing() (int, int) { return 0, 0 }

func notchCanvasSupported() bool { return false }

func prepareNotchCanvas(_ application.Window, _ islandSpec) bool { return false }

func morphNotch(_ application.Window, _, _ bool) {}

func resizeNotchCanvas(_ application.Window, _ notchSize) {}

func focusNotchWebView(_ application.Window) {}

func raiseNotchWindow(_ application.Window) {}
