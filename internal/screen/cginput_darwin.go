//go:build (darwin) && !android && !ios

package screen

import "github.com/ebitengine/purego"

var (
	cgEventCreateMouseEvent func(source uintptr, typ uint32, at cgPoint, button uint32) uintptr
	cgEventPost             func(tap uint32, event uintptr)
)

func init() {
	purego.RegisterLibFunc(&cgEventCreateMouseEvent, CoreGraphics, "CGEventCreateMouseEvent")
	purego.RegisterLibFunc(&cgEventPost, CoreGraphics, "CGEventPost")
}

const (
	cgMouseMoved        = 5
	cgLeftMouseDragged  = 6
	cgRightMouseDragged = 7
	cgOtherMouseDragged = 27
	cgHIDEventTap       = 0
	cgMouseLeft         = 0
	cgMouseRight        = 1
	cgMouseCenter       = 2
)

func postMouseMove(x, y float64, left, right, middle bool) {
	kind, button := uint32(cgMouseMoved), uint32(cgMouseLeft)
	switch {
	case left:
		kind, button = cgLeftMouseDragged, cgMouseLeft
	case right:
		kind, button = cgRightMouseDragged, cgMouseRight
	case middle:
		kind, button = cgOtherMouseDragged, cgMouseCenter
	}
	event := cgEventCreateMouseEvent(0, kind, cgPoint{X: x, Y: y}, button)
	if event == 0 {
		return
	}
	cgEventPost(cgHIDEventTap, event)
	CFRelease(event)
}
