package desktop

// Traffic light placement constants matched to Portrait's macOS sidebar card:
// .app-shell uses 12px outer padding (p-3) and the collapsed sidebar is 76px
// wide (window X = 12..88, center X = 50). Tightening the macOS 26/27 14pt
// button gap from 9pt to 5pt gives a 52pt group centered at X = 50 (12px left
// & right inside the collapsed sidebar, and aligned with expanded px-3).
const (
	macTrafficLightCenterX    = 50.0
	macTrafficLightTopInset   = 22.0
	macTrafficLightCompactGap = 5.0
	macTrafficLightClassicGap = 7.0
)

type trafficLightPoint struct {
	X float64
	Y float64
}

// computeTrafficLightOrigins computes the 3 window-button origins (close,
// miniaturize, zoom) in NSTitlebarView coordinates so the buttons stay compact
// and centered in Portrait's collapsed macOS sidebar.
func computeTrafficLightOrigins(btnW, btnH, titlebarH float64, isFlipped bool) ([3]trafficLightPoint, bool) {
	if btnW <= 0 || btnH <= 0 || titlebarH <= 0 {
		return [3]trafficLightPoint{}, false
	}
	gap := macTrafficLightClassicGap
	if btnW >= 13.5 {
		gap = macTrafficLightCompactGap
	}
	totalW := 3*btnW + 2*gap
	startX := macTrafficLightCenterX - totalW/2
	step := btnW + gap

	y := macTrafficLightTopInset
	if !isFlipped {
		y = titlebarH - macTrafficLightTopInset - btnH
	}
	if y < 0 {
		y = 0
	}
	return [3]trafficLightPoint{
		{X: startX, Y: y},
		{X: startX + step, Y: y},
		{X: startX + 2*step, Y: y},
	}, true
}
