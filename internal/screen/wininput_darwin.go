//go:build (darwin) && !android && !ios

package screen

import (
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	pinput "github.com/planckdotgg/planck/pkg/input"
)

// darwinWindowInput delivers a projected window's input straight to its
// owning process with CGEventPostToPid. The app handles the events in the
// background, so it is never raised above the viewer and the real cursor
// stays where the user left it.
type darwinWindowInput struct {
	mu      sync.Mutex
	pid     int32
	window  int64
	rect    DisplayInfo
	at      cgPoint
	held    [6]bool
	last    time.Time
	lastAt  cgPoint
	clicks  int64
	lastBtn pinput.Button
}

var (
	winInputOnce         sync.Once
	cgEventPostToPid     func(pid int32, ev uintptr)
	cgEventCreateKbd     func(src uintptr, key uint16, down bool) uintptr
	cgEventSetUnicode    func(ev uintptr, n uint64, s *uint16)
	cgEventSetInt        func(ev uintptr, field uint32, v int64)
	cgEventSetFlagsPid   func(ev uintptr, flags uint64)
	cgEventCreateBlank   func(src uintptr) uintptr
	cgEventSetType       func(ev uintptr, typ uint32)
	cgEventSetLocation   func(ev uintptr, at cgPoint)
	cgDoubleClickSeconds func() float64
)

func loadWindowInput() {
	purego.RegisterLibFunc(&cgEventPostToPid, CoreGraphics, "CGEventPostToPid")
	purego.RegisterLibFunc(&cgEventCreateKbd, CoreGraphics, "CGEventCreateKeyboardEvent")
	purego.RegisterLibFunc(&cgEventSetUnicode, CoreGraphics, "CGEventKeyboardSetUnicodeString")
	purego.RegisterLibFunc(&cgEventSetInt, CoreGraphics, "CGEventSetIntegerValueField")
	purego.RegisterLibFunc(&cgEventSetFlagsPid, CoreGraphics, "CGEventSetFlags")
	purego.RegisterLibFunc(&cgEventCreateBlank, CoreGraphics, "CGEventCreate")
	purego.RegisterLibFunc(&cgEventSetType, CoreGraphics, "CGEventSetType")
	purego.RegisterLibFunc(&cgEventSetLocation, CoreGraphics, "CGEventSetLocation")
}

const (
	cgFieldClickState     = 1
	cgFieldButtonNumber   = 3
	cgFieldScrollAxis1    = 11
	cgFieldScrollAxis2    = 12
	cgFieldScrollContin   = 88
	cgFieldWindowUnder    = 91
	cgFieldWindowHandles  = 92
	cgFieldScrollPtAxis1  = 96
	cgFieldScrollPtAxis2  = 97
	cgEventScrollWheel    = 22
	doubleClickInterval   = 400 * time.Millisecond
	doubleClickSlopPoints = 4
)

func newDarwinWindowInput() *darwinWindowInput {
	winInputOnce.Do(loadWindowInput)
	return &darwinWindowInput{}
}

// SetWindow retargets input to a window, in global points.
func (d *darwinWindowInput) SetWindow(win WindowInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pid = int32(win.PID)
	d.window = 0
	for _, c := range win.ID {
		if c < '0' || c > '9' {
			d.window = 0
			break
		}
		d.window = d.window*10 + int64(c-'0')
	}
	d.rect = DisplayInfo{X: win.X, Y: win.Y, Width: win.Width, Height: win.Height}
}

func (d *darwinWindowInput) ready() bool { return d.pid > 0 && d.rect.Width > 0 && d.rect.Height > 0 }

func (d *darwinWindowInput) post(ev uintptr) {
	if ev == 0 {
		return
	}
	if d.window != 0 {
		cgEventSetInt(ev, cgFieldWindowUnder, d.window)
		cgEventSetInt(ev, cgFieldWindowHandles, d.window)
	}
	cgEventPostToPid(d.pid, ev)
	CFRelease(ev)
}

// Send handles one WebUI event; false means it is not a window event (gamepads).
func (d *darwinWindowInput) Send(ev InputEvent) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.ready() {
		return true
	}
	switch ev.Type {
	case "move":
		d.at = cgPoint{
			X: float64(d.rect.X) + clamp01(ev.X)*float64(d.rect.Width-1),
			Y: float64(d.rect.Y) + clamp01(ev.Y)*float64(d.rect.Height-1),
		}
		kind, button := uint32(cgMouseMoved), uint32(cgMouseLeft)
		switch {
		case d.held[pinput.ButtonLeft]:
			kind, button = cgLeftMouseDragged, cgMouseLeft
		case d.held[pinput.ButtonRight]:
			kind, button = cgRightMouseDragged, cgMouseRight
		case d.held[pinput.ButtonMiddle]:
			kind, button = cgOtherMouseDragged, cgMouseCenter
		}
		d.post(cgEventCreateMouseEvent(0, kind, d.at, button))
	case "down", "up":
		d.button(planckButton(ev.Button), ev.Type == "down")
	case "button":
		d.button(planckButton(ev.Button), ev.Down)
	case "click":
		b := planckButton(ev.Button)
		d.button(b, true)
		d.button(b, false)
	case "wheel":
		e := cgEventCreateBlank(0)
		if e == 0 {
			return true
		}
		cgEventSetType(e, cgEventScrollWheel)
		cgEventSetLocation(e, d.at)
		lines := func(v int) int64 { return int64(v / pinput.WheelNotch) }
		points := func(v int) int64 { return int64(v * 40 / pinput.WheelNotch) }
		cgEventSetInt(e, cgFieldScrollAxis1, lines(ev.DY))
		cgEventSetInt(e, cgFieldScrollAxis2, -lines(ev.DX))
		cgEventSetInt(e, cgFieldScrollPtAxis1, points(ev.DY))
		cgEventSetInt(e, cgFieldScrollPtAxis2, -points(ev.DX))
		cgEventSetInt(e, cgFieldScrollContin, 1)
		d.post(e)
	case "key":
		usage := ev.Usage
		if usage == 0 {
			usage = keyUsage(ev.Key)
		}
		code, ok := pinput.MacFromHID(usage)
		if !ok {
			return true
		}
		mods := ev.Mods
		if mods == 0 {
			mods = legacyModifiers(ev)
		}
		down := ev.Down || ev.Usage == 0 && ev.Key != ""
		d.key(code, down, mods)
		if ev.Usage == 0 && ev.Key != "" && !ev.Down {
			d.key(code, false, mods)
		}
	case "text":
		units := utf16.Encode([]rune(ev.Text))
		if len(units) == 0 {
			return true
		}
		for _, down := range []bool{true, false} {
			e := cgEventCreateKbd(0, 0, down)
			if e == 0 {
				continue
			}
			cgEventSetUnicode(e, uint64(len(units)), &units[0])
			d.post(e)
		}
	default:
		return false
	}
	return true
}

func (d *darwinWindowInput) key(code uint16, down bool, mods uint8) {
	e := cgEventCreateKbd(0, code, down)
	if e == 0 {
		return
	}
	cgEventSetFlagsPid(e, cgModifierFlags(mods))
	d.post(e)
}

func (d *darwinWindowInput) button(b pinput.Button, down bool) {
	if int(b) >= len(d.held) {
		return
	}
	d.held[b] = down
	var kind, cgButton uint32
	switch b {
	case pinput.ButtonRight:
		kind, cgButton = 3, cgMouseRight
	case pinput.ButtonLeft:
		kind, cgButton = 1, cgMouseLeft
	default:
		kind, cgButton = 25, cgMouseCenter
	}
	if !down {
		kind++
	}
	if down {
		now := time.Now()
		near := abs64(d.at.X-d.lastAt.X) <= doubleClickSlopPoints && abs64(d.at.Y-d.lastAt.Y) <= doubleClickSlopPoints
		if b == d.lastBtn && near && now.Sub(d.last) <= doubleClickInterval {
			d.clicks++
		} else {
			d.clicks = 1
		}
		d.last, d.lastAt, d.lastBtn = now, d.at, b
	}
	e := cgEventCreateMouseEvent(0, kind, d.at, cgButton)
	if e == 0 {
		return
	}
	cgEventSetInt(e, cgFieldClickState, max(d.clicks, 1))
	if kind >= 25 {
		cgEventSetInt(e, cgFieldButtonNumber, 2)
	}
	d.post(e)
}

// cgModifierFlags converts HID modifier bits to CGEventFlags.
func cgModifierFlags(mods uint8) uint64 {
	var f uint64
	for _, m := range []struct {
		mod          uint8
		generic, dev uint64
	}{
		{pinput.ModLeftControl, 0x40000, 0x0001}, {pinput.ModRightControl, 0x40000, 0x2000},
		{pinput.ModLeftShift, 0x20000, 0x0002}, {pinput.ModRightShift, 0x20000, 0x0004},
		{pinput.ModLeftGUI, 0x100000, 0x0008}, {pinput.ModRightGUI, 0x100000, 0x0010},
		{pinput.ModLeftAlt, 0x80000, 0x0020}, {pinput.ModRightAlt, 0x80000, 0x0040},
	} {
		if mods&m.mod != 0 {
			f |= m.generic | m.dev
		}
	}
	return f
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func abs64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
