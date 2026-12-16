//go:build darwin

package desktop

import (
	"math"
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	nsWindowCloseButton       = uint(0)
	nsWindowMiniaturizeButton = uint(1)
	nsWindowZoomButton        = uint(2)
	nsWindowStyleFullScreen   = uint(1 << 14)
)

var (
	tlSelOnce         sync.Once
	selStyleMask      objc.SEL
	selStandardButton objc.SEL
	selSuperview      objc.SEL
	selBounds         objc.SEL
	selFrame          objc.SEL
	selIsFlipped      objc.SEL
	selSetFrameOrigin objc.SEL
	selSetAlphaValue  objc.SEL
)

func initTrafficLightSelectors() {
	tlSelOnce.Do(func() {
		selStyleMask = objc.RegisterName("styleMask")
		selStandardButton = objc.RegisterName("standardWindowButton:")
		selSuperview = objc.RegisterName("superview")
		selBounds = objc.RegisterName("bounds")
		selFrame = objc.RegisterName("frame")
		selIsFlipped = objc.RegisterName("isFlipped")
		selSetFrameOrigin = objc.RegisterName("setFrameOrigin:")
		selSetAlphaValue = objc.RegisterName("setAlphaValue:")
	})
}

// configureTrafficLights tightens and centers the macOS window traffic lights
// inside Portrait's sidebar and keeps them positioned across window relayouts.
func configureTrafficLights(window *application.WebviewWindow) {
	configureTrafficLightsLayout(window, sidebarTrafficLights)
}

func configureTrafficLightsLayout(window *application.WebviewWindow, layout trafficLightLayout) {
	if window == nil {
		return
	}
	initTrafficLightSelectors()

	apply := func() {
		application.InvokeAsync(func() {
			applyTrafficLightsMainThread(window, layout)
		})
	}

	apply()
	reapplyEvents := []events.WindowEventType{
		events.Mac.WindowShow,
		events.Mac.WindowDidOrderOnScreen,
		events.Mac.WindowDidExpose,
		events.Mac.WindowDidResize,
		events.Mac.WindowDidBecomeKey,
		events.Mac.WindowDidResignKey,
		events.Mac.WindowDidDeminiaturize,
		events.Mac.WindowDidExitFullScreen,
		events.Mac.WindowDidChangeScreen,
		events.Mac.WindowDidChangeToolbar,
		events.Mac.WindowDidUpdate,
		events.Mac.WebViewDidFinishNavigation,
	}
	for _, ev := range reapplyEvents {
		window.OnWindowEvent(ev, func(_ *application.WindowEvent) {
			apply()
		})
	}
}

func setWindowAlpha(window *application.WebviewWindow, alpha float64) {
	if window == nil {
		return
	}
	initTrafficLightSelectors()
	if ptr := window.NativeWindow(); ptr != nil {
		objc.Send[struct{}](objc.ID(uintptr(ptr)), selSetAlphaValue, alpha)
	}
}

func refreshPopoutTrafficLights(window *application.WebviewWindow) {
	if window == nil {
		return
	}
	initTrafficLightSelectors()
	applyTrafficLightsMainThread(window, popoutTrafficLights)
}

func applyTrafficLightsMainThread(window *application.WebviewWindow, layout trafficLightLayout) {
	ptr := window.NativeWindow()
	if ptr == nil {
		return
	}
	nsWin := objc.ID(uintptr(ptr))
	if nsWin == 0 {
		return
	}
	if objc.Send[uint](nsWin, selStyleMask)&nsWindowStyleFullScreen != 0 {
		return
	}
	buttons := [3]objc.ID{
		objc.Send[objc.ID](nsWin, selStandardButton, nsWindowCloseButton),
		objc.Send[objc.ID](nsWin, selStandardButton, nsWindowMiniaturizeButton),
		objc.Send[objc.ID](nsWin, selStandardButton, nsWindowZoomButton),
	}
	for _, btn := range buttons {
		if btn == 0 {
			return
		}
	}
	superview := objc.Send[objc.ID](buttons[0], selSuperview)
	if superview == 0 {
		return
	}
	superBounds := objc.Send[cgRect](superview, selBounds)
	closeFrame := objc.Send[cgRect](buttons[0], selFrame)
	isFlipped := objc.Send[bool](superview, selIsFlipped)

	targets, ok := layoutTrafficLights(layout, closeFrame.Size.Width, closeFrame.Size.Height, superBounds.Size.Height, isFlipped)
	if !ok {
		return
	}
	for idx, btn := range buttons {
		cur := objc.Send[cgRect](btn, selFrame)
		if math.Abs(cur.Origin.X-targets[idx].X) < 0.5 && math.Abs(cur.Origin.Y-targets[idx].Y) < 0.5 {
			continue
		}
		objc.Send[struct{}](btn, selSetFrameOrigin, cgPoint{X: targets[idx].X, Y: targets[idx].Y})
	}
}
