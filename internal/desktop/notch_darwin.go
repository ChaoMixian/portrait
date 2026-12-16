//go:build darwin

package desktop

import (
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const notchSupported = true

const (
	// housingRadius and housingWing shape the closed outline over the camera
	// housing; islandWing is the wider flare of the expanded island.
	housingRadius = 10.0
	housingWing   = 8.0
	islandWing    = 18.0
)

type nsEdgeInsets struct{ Top, Left, Bottom, Right float64 }

var (
	pinnedNotchClassesMu sync.Mutex
	pinnedNotchClasses   = map[objc.Class]bool{}

	notchCanvasMu sync.Mutex
	notchCanvases = map[uintptr]*notchCanvas{}
)

// notchCanvas is the state of a notch window: a masked web view that morphs
// between the camera housing and the expanded island.
type notchCanvas struct {
	mask       objc.ID
	width      float64 // window width
	height     float64 // window height
	inset      float64 // camera housing height
	housingW   float64 // camera housing width
	contentW   float64 // expanded island width
	contentH   float64 // expanded island height
	openRadius float64
}

func nSel(name string) objc.SEL { return objc.RegisterName(name) }

func nClass(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func nResponds(o objc.ID, selector string) bool {
	return o != 0 && objc.Send[bool](o, nSel("respondsToSelector:"), nSel(selector))
}

// pinNotchFrame stops AppKit from pushing a notch window below the menu bar.
// A regular (Dock) application gets its windows constrained to the visible
// frame when they are shown, which drops the camera-housing window by the
// menu bar height; Wails' own example only avoids it by running as an
// accessory app. Overriding constrainFrameRect:toScreen: on the notch window
// class keeps the frame Wails computes, flush with the top of the display.
func pinNotchFrame(window application.Window) bool {
	if window == nil {
		return false
	}
	ptr := window.NativeWindow()
	if ptr == nil {
		return false
	}
	cls := objc.ID(uintptr(ptr)).Class()
	if cls == 0 {
		return false
	}
	pinnedNotchClassesMu.Lock()
	defer pinnedNotchClassesMu.Unlock()
	if pinnedNotchClasses[cls] {
		return true
	}
	imp := objc.NewIMP(func(_ objc.ID, _ objc.SEL, frame cgRect, _ objc.ID) cgRect { return frame })
	const types = "{CGRect={CGPoint=dd}{CGSize=dd}}@:{CGRect={CGPoint=dd}{CGSize=dd}}@"
	cls.AddMethod(nSel("constrainFrameRect:toScreen:"), imp, types)
	pinnedNotchClasses[cls] = true
	return true
}

// cameraHousing returns the camera housing's width and height in points, read
// from the gap between the screen's auxiliary top areas. Width is 0 on a
// display without a housing.
func cameraHousing() (int, int) {
	size := application.InvokeSyncWithResult(func() housingSize {
		screens := nClass("NSScreen").Send(nSel("screens"))
		if screens == 0 || objc.Send[uint](screens, nSel("count")) == 0 {
			return housingSize{}
		}
		screen := objc.Send[objc.ID](screens, nSel("objectAtIndex:"), uint(0))
		if screen == 0 || !nResponds(screen, "safeAreaInsets") {
			return housingSize{}
		}
		insets := objc.Send[nsEdgeInsets](screen, nSel("safeAreaInsets"))
		height := int(insets.Top + 0.5)
		width := 0
		if nResponds(screen, "auxiliaryTopLeftArea") && nResponds(screen, "auxiliaryTopRightArea") {
			left := objc.Send[cgRect](screen, nSel("auxiliaryTopLeftArea"))
			right := objc.Send[cgRect](screen, nSel("auxiliaryTopRightArea"))
			gap := right.Origin.X - (left.Origin.X + left.Size.Width)
			if gap > 0 {
				width = int(gap + 0.5)
			}
		}
		return housingSize{width: width, height: height}
	})
	return size.width, size.height
}

type housingSize struct{ width, height int }

// notchCanvasSupported reports whether the native shape mask can be built:
// NSBezierPath exposes CGPath from macOS 14, which the mask animation needs.
func notchCanvasSupported() bool {
	return application.InvokeSyncWithResult(func() bool {
		return nResponds(nClass("NSBezierPath"), "instancesRespondToSelector:") &&
			objc.Send[bool](nClass("NSBezierPath"), nSel("instancesRespondToSelector:"), nSel("CGPath"))
	})
}

// prepareNotchCanvas turns a Wails notch window into a canvas the page fills:
// its fixed black shape is hidden, the web view covers the whole window, and a
// shape mask clips everything to the island outline.
func prepareNotchCanvas(window application.Window, contentW, contentH, inset, housingW int, openRadius float64) bool {
	if window == nil || contentW <= 0 || contentH <= 0 {
		return false
	}
	native := window.NativeWindow()
	if native == nil {
		return false
	}
	ptr := uintptr(native)
	nsWin := objc.ID(ptr)
	notchCanvasMu.Lock()
	defer notchCanvasMu.Unlock()
	if _, ok := notchCanvases[ptr]; ok {
		return true
	}
	ok := application.InvokeSyncWithResult(func() bool {
		root := objc.Send[objc.ID](nsWin, nSel("contentView"))
		if root == 0 {
			return false
		}
		bounds := objc.Send[cgRect](root, nSel("bounds"))

		subviews := objc.Send[objc.ID](root, nSel("subviews"))
		webView := objc.ID(0)
		if subviews != 0 {
			count := objc.Send[uint](subviews, nSel("count"))
			for i := uint(0); i < count; i++ {
				view := objc.Send[objc.ID](subviews, nSel("objectAtIndex:"), i)
				if view != 0 && nResponds(view, "isKindOfClass:") &&
					objc.Send[bool](view, nSel("isKindOfClass:"), nClass("WKWebView")) {
					webView = view
					continue
				}
				objc.Send[struct{}](view, nSel("setHidden:"), true)
			}
		}
		if webView == 0 {
			return false
		}
		objc.Send[struct{}](webView, nSel("setFrame:"), bounds)
		const widthSizable, heightSizable = 1 << 1, 1 << 4
		objc.Send[struct{}](webView, nSel("setAutoresizingMask:"), uint(widthSizable|heightSizable))

		objc.Send[struct{}](root, nSel("setWantsLayer:"), true)
		rootLayer := objc.Send[objc.ID](root, nSel("layer"))
		if rootLayer == 0 {
			return false
		}
		mask := objc.Send[objc.ID](nClass("CAShapeLayer"), nSel("alloc")).Send(nSel("init"))
		if mask == 0 {
			return false
		}
		objc.Send[struct{}](mask, nSel("setFrame:"), bounds)
		canvas := &notchCanvas{
			mask:       mask,
			width:      bounds.Size.Width,
			height:     bounds.Size.Height,
			inset:      float64(inset),
			housingW:   float64(housingW),
			contentW:   float64(contentW),
			contentH:   float64(contentH),
			openRadius: openRadius,
		}
		if canvas.housingW <= 0 {
			canvas.housingW = canvas.contentW
		}
		objc.Send[struct{}](mask, nSel("setPath:"), canvas.path(false))
		objc.Send[struct{}](rootLayer, nSel("setMask:"), mask)
		notchCanvases[ptr] = canvas
		return true
	})
	return ok
}

// path builds the island outline in the content view's layer coordinates,
// which start at the window's bottom-left. Both states share one path
// structure so Core Animation can interpolate them: the body has rounded
// bottom corners and the top edge flares outward through a concave curve, so
// the island blends into the camera housing instead of ending in a rectangle.
func (c *notchCanvas) path(open bool) objc.ID {
	width, height, radius, wing := c.housingW, c.inset, housingRadius, housingWing
	if open {
		width, height, radius = c.contentW, c.contentH, c.openRadius
		wing = islandWing
	}
	if height <= 0 {
		height = c.inset
	}
	if radius > height/2 {
		radius = height / 2
	}
	if radius > width/2 {
		radius = width / 2
	}
	if limit := (c.width - width) / 2; wing > limit {
		wing = limit
	}
	if wing < 0 {
		wing = 0
	}
	x0 := (c.width - width) / 2
	x1 := x0 + width
	y0 := c.height - height
	y1 := c.height
	const kappa = 0.5522847498
	k := radius * kappa

	path := objc.Send[objc.ID](nClass("NSBezierPath"), nSel("bezierPath"))
	objc.Send[struct{}](path, nSel("moveToPoint:"), cgPoint{X: x0 - wing, Y: y1})
	objc.Send[struct{}](path, nSel("lineToPoint:"), cgPoint{X: x1 + wing, Y: y1})
	objc.Send[struct{}](path, nSel("curveToPoint:controlPoint1:controlPoint2:"),
		cgPoint{X: x1, Y: y1 - wing},
		cgPoint{X: x1 + wing*0.42, Y: y1},
		cgPoint{X: x1, Y: y1 - wing*0.42})
	objc.Send[struct{}](path, nSel("lineToPoint:"), cgPoint{X: x1, Y: y0 + radius})
	objc.Send[struct{}](path, nSel("curveToPoint:controlPoint1:controlPoint2:"),
		cgPoint{X: x1 - radius, Y: y0},
		cgPoint{X: x1, Y: y0 + radius - k},
		cgPoint{X: x1 - radius + k, Y: y0})
	objc.Send[struct{}](path, nSel("lineToPoint:"), cgPoint{X: x0 + radius, Y: y0})
	objc.Send[struct{}](path, nSel("curveToPoint:controlPoint1:controlPoint2:"),
		cgPoint{X: x0, Y: y0 + radius},
		cgPoint{X: x0 + radius - k, Y: y0},
		cgPoint{X: x0, Y: y0 + radius - k})
	objc.Send[struct{}](path, nSel("lineToPoint:"), cgPoint{X: x0, Y: y1 - wing})
	objc.Send[struct{}](path, nSel("curveToPoint:controlPoint1:controlPoint2:"),
		cgPoint{X: x0 - wing, Y: y1},
		cgPoint{X: x0, Y: y1 - wing*0.42},
		cgPoint{X: x0 - wing*0.42, Y: y1})
	objc.Send[struct{}](path, nSel("closePath"))
	return objc.Send[objc.ID](path, nSel("CGPath"))
}

// morphNotch animates the island shape between the camera housing and the
// expanded panel. Without animation it snaps, which is also the fallback used
// before the first show.
func morphNotch(window application.Window, open, animated bool) bool {
	if window == nil {
		return false
	}
	native := window.NativeWindow()
	if native == nil {
		return false
	}
	ptr := uintptr(native)
	notchCanvasMu.Lock()
	canvas := notchCanvases[ptr]
	notchCanvasMu.Unlock()
	if canvas == nil {
		return false
	}
	application.InvokeAsync(func() {
		target := canvas.path(open)
		from := objc.Send[objc.ID](canvas.mask, nSel("presentationLayer"))
		if from == 0 {
			from = canvas.mask
		}
		fromPath := objc.Send[objc.ID](from, nSel("path"))
		if fromPath == 0 {
			fromPath = objc.Send[objc.ID](canvas.mask, nSel("path"))
		}
		class := nClass("CATransaction")
		class.Send(nSel("begin"))
		class.Send(nSel("setDisableActions:"), true)
		objc.Send[struct{}](canvas.mask, nSel("setPath:"), target)
		class.Send(nSel("commit"))
		if !animated {
			return
		}
		animation := objc.Send[objc.ID](nClass("CABasicAnimation"), nSel("animationWithKeyPath:"), nsString("path"))
		if animation == 0 {
			return
		}
		duration := 0.44
		curve := [4]float64{0.34, 0.9, 0.2, 1}
		if !open {
			duration = 0.3
			curve = [4]float64{0.4, 0, 0.8, 1}
		}
		timing := nClass("CAMediaTimingFunction").Send(nSel("functionWithControlPoints::::"),
			float32(curve[0]), float32(curve[1]), float32(curve[2]), float32(curve[3]))
		objc.Send[struct{}](animation, nSel("setDuration:"), duration)
		objc.Send[struct{}](animation, nSel("setTimingFunction:"), timing)
		objc.Send[struct{}](animation, nSel("setFromValue:"), fromPath)
		objc.Send[struct{}](animation, nSel("setToValue:"), target)
		objc.Send[struct{}](canvas.mask, nSel("addAnimation:forKey:"), animation, nsString("morph"))
	})
	return true
}

func nsString(value string) objc.ID {
	return nClass("NSString").Send(nSel("stringWithUTF8String:"), value)
}

// focusNotchWebView makes a notch panel key and hands keyboard focus to its
// web view, as hovering the panel does, so typing works right after the
// global shortcut without activating the application.
func focusNotchWebView(window application.Window) {
	if window == nil {
		return
	}
	native := window.NativeWindow()
	if native == nil {
		return
	}
	application.InvokeAsync(func() {
		nsWin := objc.ID(uintptr(native))
		objc.Send[struct{}](nsWin, nSel("orderFrontRegardless"))
		objc.Send[struct{}](nsWin, nSel("makeKeyWindow"))
		root := objc.Send[objc.ID](nsWin, nSel("contentView"))
		if root == 0 {
			return
		}
		subviews := objc.Send[objc.ID](root, nSel("subviews"))
		if subviews == 0 {
			return
		}
		count := objc.Send[uint](subviews, nSel("count"))
		for i := uint(0); i < count; i++ {
			view := objc.Send[objc.ID](subviews, nSel("objectAtIndex:"), i)
			if view != 0 && objc.Send[bool](view, nSel("isKindOfClass:"), nClass("WKWebView")) {
				objc.Send[bool](nsWin, nSel("makeFirstResponder:"), view)
				return
			}
		}
	})
}
