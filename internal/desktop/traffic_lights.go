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

// trafficLightLayout places the compact traffic-light group. Left pins the
// close button's X; when zero the group is centered on CenterX. CenterY pins
// the vertical center from the top edge; when zero TopInset is used instead.
type trafficLightLayout struct {
	Left     float64
	CenterX  float64
	CenterY  float64
	TopInset float64
}

// sidebarTrafficLights centers the buttons inside the collapsed main sidebar.
var sidebarTrafficLights = trafficLightLayout{CenterX: macTrafficLightCenterX, TopInset: macTrafficLightTopInset}

// popoutTrafficLights aligns the buttons with the 34px titlebar of a
// standalone workspace window.
var popoutTrafficLights = trafficLightLayout{Left: 14, CenterY: 17}

// layoutTrafficLights computes the 3 window-button origins (close,
// miniaturize, zoom) in NSTitlebarView coordinates.
func layoutTrafficLights(layout trafficLightLayout, btnW, btnH, titlebarH float64, isFlipped bool) ([3]trafficLightPoint, bool) {
	if btnW <= 0 || btnH <= 0 || titlebarH <= 0 {
		return [3]trafficLightPoint{}, false
	}
	gap := macTrafficLightClassicGap
	if btnW >= 13.5 {
		gap = macTrafficLightCompactGap
	}
	totalW := 3*btnW + 2*gap
	startX := layout.CenterX - totalW/2
	if layout.Left > 0 {
		startX = layout.Left
	}
	step := btnW + gap

	y := layout.TopInset
	if layout.CenterY > 0 {
		y = layout.CenterY - btnH/2
	}
	if !isFlipped {
		y = titlebarH - y - btnH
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
