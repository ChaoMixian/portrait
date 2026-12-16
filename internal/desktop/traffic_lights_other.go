//go:build !darwin

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

func configureTrafficLights(_ *application.WebviewWindow) {}

func configureTrafficLightsLayout(_ *application.WebviewWindow, _ trafficLightLayout) {}

func setWindowAlpha(_ *application.WebviewWindow, _ float64) {}

func refreshPopoutTrafficLights(_ *application.WebviewWindow) {}
