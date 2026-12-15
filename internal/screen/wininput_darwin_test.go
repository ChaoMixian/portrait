//go:build darwin && !android && !ios

package screen

import (
	"context"
	"testing"

	"github.com/ebitengine/purego"
	pinput "github.com/planckdotgg/planck/pkg/input"
)

type windowInputRecord struct {
	pid                            int32
	kind                           uint32
	window, under, handles, clicks int64
	flags                          uint64
	at                             cgPoint
}

// Inspect real CoreGraphics events without posting them to the desktop.
func recordWindowInput(t *testing.T) (*darwinWindowInput, *[]windowInputRecord) {
	t.Helper()
	d := newDarwinWindowInput()
	d.prepareKeyboard = func(int32, int64) bool { return true }
	var getInt func(uintptr, uint32) int64
	var getType func(uintptr) uint32
	var getFlags func(uintptr) uint64
	var getLocation func(uintptr) cgPoint
	purego.RegisterLibFunc(&getInt, CoreGraphics, "CGEventGetIntegerValueField")
	purego.RegisterLibFunc(&getType, CoreGraphics, "CGEventGetType")
	purego.RegisterLibFunc(&getFlags, CoreGraphics, "CGEventGetFlags")
	purego.RegisterLibFunc(&getLocation, CoreGraphics, "CGEventGetLocation")
	var records []windowInputRecord
	d.postEvent = func(pid int32, ev uintptr) {
		records = append(records, windowInputRecord{
			pid: pid, kind: getType(ev), window: getInt(ev, cgFieldWindowNumber),
			under: getInt(ev, cgFieldWindowUnder), handles: getInt(ev, cgFieldWindowHandles),
			clicks: getInt(ev, cgFieldClickState), flags: getFlags(ev), at: getLocation(ev),
		})
	}
	t.Cleanup(d.Close)
	if d.source == 0 {
		t.Fatal("could not create private event source")
	}
	d.SetWindow(WindowInfo{ID: "42", PID: 123, X: -500, Y: 100, Width: 201, Height: 101})
	return d, &records
}

func TestDarwinWindowInputRouting(t *testing.T) {
	d, records := recordWindowInput(t)
	for _, ev := range []InputEvent{
		{Type: "move", X: 0.25, Y: 0.75},
		{Type: "key", Usage: pinput.KeyLeftShift, Down: true, Mods: pinput.ModLeftShift},
		{Type: "down", Button: 1},
		{Type: "moveRel", DX: 10, DY: -20},
		{Type: "wheel", DY: 120},
		{Type: "up", Button: 1},
		{Type: "key", Usage: pinput.KeyLeftShift},
		{Type: "text", Text: "后台🙂"},
	} {
		if !d.Send(ev) {
			t.Fatalf("%s fell through to global input", ev.Type)
		}
	}
	if len(*records) != 9 {
		t.Fatalf("events: %+v", *records)
	}
	for _, r := range *records {
		if r.pid != 123 || r.window != 42 {
			t.Errorf("event missing window routing: %+v", r)
		}
		if r.kind >= 1 && r.kind <= 7 && (r.under != 42 || r.handles != 42) {
			t.Errorf("mouse event missing hit-test routing: %+v", r)
		}
	}
	drag := (*records)[3]
	if drag.kind != cgLeftMouseDragged || drag.at != (cgPoint{X: -440, Y: 155}) || drag.flags&0x20000 == 0 {
		t.Errorf("relative shift-drag: %+v", drag)
	}
	if (*records)[4].flags&0x20000 == 0 {
		t.Error("wheel lost held Shift")
	}
	if (*records)[7].flags != 0 || (*records)[8].flags != 0 {
		t.Error("composed text inherited modifier flags")
	}
}

func TestDarwinWindowInputRetargetAndClose(t *testing.T) {
	d, records := recordWindowInput(t)
	d.Send(InputEvent{Type: "key", Usage: pinput.KeyA, Down: true})
	d.Send(InputEvent{Type: "down", Button: 1})
	*records = nil
	d.SetWindow(WindowInfo{ID: "43", PID: 456, Width: 100, Height: 100})
	if len(*records) != 2 {
		t.Fatalf("retarget did not release input: %+v", *records)
	}
	for _, r := range *records {
		if r.pid != 123 || r.window != 42 || (r.kind != 11 && r.kind != 2) {
			t.Errorf("release went to new window: %+v", r)
		}
	}
	d.Send(InputEvent{Type: "key", Usage: pinput.KeyA, Down: true})
	d.Send(InputEvent{Type: "down", Button: 3})
	*records = nil
	d.Close()
	if len(*records) != 2 {
		t.Fatalf("close did not release input: %+v", *records)
	}
	for _, r := range *records {
		if r.pid != 456 || r.window != 43 || (r.kind != 11 && r.kind != 4) {
			t.Errorf("bad close release: %+v", r)
		}
	}
	*records = nil
	d.Close()
	d.SetWindow(WindowInfo{ID: "44", PID: 789, Width: 100, Height: 100})
	d.Send(InputEvent{Type: "click", Button: 1})
	if len(*records) != 0 || d.source != 0 {
		t.Error("closed input was resurrected")
	}
}

func TestDarwinWindowInputGeometryAndDoubleClick(t *testing.T) {
	d, records := recordWindowInput(t)
	d.Send(InputEvent{Type: "move", X: 0.25, Y: 0.75})
	d.SetWindow(WindowInfo{ID: "42", PID: 123, X: 100, Y: -200, Width: 401, Height: 201})
	*records = nil
	d.Send(InputEvent{Type: "click", Button: 1, Double: true})
	if len(*records) != 4 {
		t.Fatalf("double click events: %+v", *records)
	}
	for i, r := range *records {
		if r.at != (cgPoint{X: 200, Y: -50}) || r.clicks != int64(i/2+1) {
			t.Errorf("click after window move: %+v", r)
		}
	}
}

func TestDarwinWindowInputInvalidTargetDoesNotFallThrough(t *testing.T) {
	d, records := recordWindowInput(t)
	for _, id := range []string{"", "0", "-1", "abc", "4294967296", "184467440737095516160"} {
		d.SetWindow(WindowInfo{ID: id, PID: 123, Width: 100, Height: 100})
		for _, kind := range []string{"move", "moveRel", "click", "key", "text", "future-event"} {
			if !d.Send(InputEvent{Type: kind, Text: "x", Usage: pinput.KeyA}) {
				t.Errorf("%s fell through for %q", kind, id)
			}
		}
	}
	if len(*records) != 0 {
		t.Fatalf("invalid target received events: %+v", *records)
	}
}

func TestDarwinWindowInputUnavailableKeyboardTarget(t *testing.T) {
	d, records := recordWindowInput(t)
	d.prepareKeyboard = func(int32, int64) bool { return false }
	for _, ev := range []InputEvent{
		{Type: "key", Usage: pinput.KeyA, Down: true},
		{Type: "text", Text: "do not send to another document"},
	} {
		if !d.Send(ev) {
			t.Fatal("keyboard event fell through to global input")
		}
	}
	if len(*records) != 0 {
		t.Fatal("posted keys without selecting their target")
	}
}

func TestDarwinFusionBackendKeepsRelativeInputPrivate(t *testing.T) {
	d, records := recordWindowInput(t)
	// No global injector: this must travel through the window path.
	b := &darwinBackend{windowID: "42", win: d}
	if err := b.SendInput(context.Background(), InputEvent{Type: "moveRel", DX: 5}, 100, 100); err != nil {
		t.Fatal(err)
	}
	if len(*records) != 1 || (*records)[0].window != 42 {
		t.Fatal("relative move escaped window routing")
	}
	b.Close()
	before := len(*records)
	if err := b.SendInput(context.Background(), InputEvent{Type: "text", Text: "late input"}, 100, 100); err != nil {
		t.Fatal(err)
	}
	if len(*records) != before {
		t.Fatal("closed backend still accepted window input")
	}
}
