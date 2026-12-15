//go:build darwin && !android && !ios

package screen

import (
	"math"
	"strconv"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	pinput "github.com/planckdotgg/planck/pkg/input"
)

// darwinWindowInput delivers a projected window's input straight to its
// owning process with CGEventPostToPid. Window routing is also necessary:
// the PID and the public window-under-pointer fields alone leave AppKit
// mouse events with windowNumber=0 and keys go to the app's key window.
// No activation, window raising or global mouse injection is performed.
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
	source  uintptr
	keys    map[uint16]bool
	mods    uint8
	closed  bool
	// postEvent is replaceable in tests; it does not take ownership of ev.
	postEvent       func(pid int32, ev uintptr)
	prepareKeyboard func(pid int32, window int64) bool
}

var (
	winInputOnce        sync.Once
	cgEventPostToPid    func(pid int32, ev uintptr)
	cgEventCreateKbd    func(src uintptr, key uint16, down bool) uintptr
	cgEventSetUnicode   func(ev uintptr, n uint64, s *uint16)
	cgEventSetInt       func(ev uintptr, field uint32, v int64)
	cgEventSetFlagsPid  func(ev uintptr, flags uint64)
	cgEventCreateBlank  func(src uintptr) uintptr
	cgEventSetType      func(ev uintptr, typ uint32)
	cgEventSetLocation  func(ev uintptr, at cgPoint)
	cgEventSourceCreate func(stateID int32) uintptr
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
	purego.RegisterLibFunc(&cgEventSourceCreate, CoreGraphics, "CGEventSourceCreate")
}

const (
	// AppKit's windowNumber field in a CGEvent. This is not a public
	// CGEventField constant; the opt-in AppKit fixture checks its behavior
	// on the running macOS version. Fields 91/92 do not substitute for it.
	cgFieldWindowNumber   = 51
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
	return &darwinWindowInput{
		// A private event source prevents physical modifier/button state
		// from leaking into an independent fusion session.
		source:          cgEventSourceCreate(-1),
		keys:            make(map[uint16]bool),
		postEvent:       cgEventPostToPid,
		prepareKeyboard: prepareWindowKeyboard,
	}
}

// SetWindow retargets input to a window, in global points.
func (d *darwinWindowInput) SetWindow(win WindowInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	wid, err := strconv.ParseUint(win.ID, 10, 32)
	if err != nil || wid == 0 || win.PID <= 0 || int64(win.PID) > math.MaxInt32 || win.Width <= 0 || win.Height <= 0 {
		wid, win.PID = 0, 0
	}
	x, y := 0.5, 0.5
	if d.pid != int32(win.PID) || d.window != int64(wid) {
		d.releaseLocked()
		d.last, d.clicks = time.Time{}, 0
	} else if d.rect.Width > 1 && d.rect.Height > 1 {
		x = clamp01((d.at.X - float64(d.rect.X)) / float64(d.rect.Width-1))
		y = clamp01((d.at.Y - float64(d.rect.Y)) / float64(d.rect.Height-1))
	}
	d.pid, d.window = int32(win.PID), int64(wid)
	d.rect = DisplayInfo{X: win.X, Y: win.Y, Width: win.Width, Height: win.Height}
	d.at = cgPoint{X: float64(win.X) + x*float64(win.Width-1), Y: float64(win.Y) + y*float64(win.Height-1)}
}

func (d *darwinWindowInput) ready() bool {
	return !d.closed && d.source != 0 && d.pid > 0 && d.window > 0 && d.rect.Width > 0 && d.rect.Height > 0
}

func (d *darwinWindowInput) post(ev uintptr) {
	if ev == 0 {
		return
	}
	if d.window != 0 {
		cgEventSetInt(ev, cgFieldWindowNumber, d.window)
		cgEventSetInt(ev, cgFieldWindowUnder, d.window)
		cgEventSetInt(ev, cgFieldWindowHandles, d.window)
	}
	d.postEvent(d.pid, ev)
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
	case "move", "moveRel":
		if ev.Type == "moveRel" {
			d.at.X = math.Max(float64(d.rect.X), math.Min(float64(d.rect.X+d.rect.Width-1), d.at.X+float64(ev.DX)))
			d.at.Y = math.Max(float64(d.rect.Y), math.Min(float64(d.rect.Y+d.rect.Height-1), d.at.Y+float64(ev.DY)))
		} else {
			if math.IsNaN(ev.X) || math.IsNaN(ev.Y) || math.IsInf(ev.X, 0) || math.IsInf(ev.Y, 0) {
				return true
			}
			d.at = cgPoint{
				X: float64(d.rect.X) + clamp01(ev.X)*float64(d.rect.Width-1),
				Y: float64(d.rect.Y) + clamp01(ev.Y)*float64(d.rect.Height-1),
			}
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
		e := cgEventCreateMouseEvent(d.source, kind, d.at, button)
		if e != 0 {
			cgEventSetFlagsPid(e, cgModifierFlags(d.mods))
			d.post(e)
		}
	case "down", "up":
		d.button(planckButton(ev.Button), ev.Type == "down")
	case "button":
		d.button(planckButton(ev.Button), ev.Down)
	case "click":
		b := planckButton(ev.Button)
		d.button(b, true)
		d.button(b, false)
		if ev.Double {
			d.button(b, true)
			d.button(b, false)
		}
	case "wheel":
		e := cgEventCreateBlank(d.source)
		if e == 0 {
			return true
		}
		cgEventSetType(e, cgEventScrollWheel)
		cgEventSetLocation(e, d.at)
		cgEventSetFlagsPid(e, cgModifierFlags(d.mods))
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
		windowKeyboardMu.Lock()
		defer windowKeyboardMu.Unlock()
		if !d.prepareKeyboard(d.pid, d.window) {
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
		windowKeyboardMu.Lock()
		defer windowKeyboardMu.Unlock()
		if !d.prepareKeyboard(d.pid, d.window) {
			return true
		}
		for _, down := range []bool{true, false} {
			e := cgEventCreateKbd(d.source, 0, down)
			if e == 0 {
				continue
			}
			cgEventSetUnicode(e, uint64(len(units)), &units[0])
			cgEventSetFlagsPid(e, 0)
			d.post(e)
		}
	case "gamepad":
		return false
	}
	return true
}

func (d *darwinWindowInput) key(code uint16, down bool, mods uint8) {
	d.mods = mods
	if down {
		d.keys[code] = true
	} else {
		delete(d.keys, code)
	}
	e := cgEventCreateKbd(d.source, code, down)
	if e == 0 {
		return
	}
	cgEventSetFlagsPid(e, cgModifierFlags(mods))
	d.post(e)
}

func (d *darwinWindowInput) button(b pinput.Button, down bool) {
	if b != pinput.ButtonLeft && b != pinput.ButtonRight && b != pinput.ButtonMiddle {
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
	e := cgEventCreateMouseEvent(d.source, kind, d.at, cgButton)
	if e == 0 {
		return
	}
	cgEventSetInt(e, cgFieldClickState, max(d.clicks, 1))
	cgEventSetFlagsPid(e, cgModifierFlags(d.mods))
	if kind >= 25 {
		cgEventSetInt(e, cgFieldButtonNumber, 2)
	}
	d.post(e)
}

// releaseLocked targets releases to the old window before retargeting or
// disconnecting, including when the client disappears mid-drag/shortcut.
func (d *darwinWindowInput) releaseLocked() {
	if d.ready() {
		for code := range d.keys {
			d.key(code, false, 0)
		}
		d.mods = 0
		for b, held := range d.held {
			if held {
				d.button(pinput.Button(b), false)
			}
		}
	}
	clear(d.keys)
	d.held, d.mods = [6]bool{}, 0
}

func (d *darwinWindowInput) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.releaseLocked()
	d.closed = true
	if d.source != 0 {
		CFRelease(d.source)
		d.source = 0
	}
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
