//go:build darwin && !android && !ios

package screen

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type inputFixtureState struct {
	PID     int
	Windows []struct {
		ID                  int
		X, Y, Width, Height int
		Text                string
	}
	Events []struct {
		Type, Window int
		Flags        uint64
	}
}

func TestLiveDarwinBackgroundInput(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_WINDOW_INPUT") == "" {
		t.Skip("set PORTRAIT_LIVE_WINDOW_INPUT=1 to run the disposable AppKit input fixture")
	}
	initPermAPIs()
	if axIsProcessTrusted == nil || !axIsProcessTrusted() {
		t.Fatal("Accessibility permission is required for the input test")
	}
	if err := ensureAppKit(); err != nil {
		t.Fatal(err)
	}
	frontPID := func() int32 {
		var pid int32
		withAutoreleasePool(func() {
			ws := objc.ID(objc.GetClass("NSWorkspace")).Send(sel("sharedWorkspace"))
			pid = objc.Send[int32](ws.Send(sel("frontmostApplication")), sel("processIdentifier"))
		})
		return pid
	}
	front := frontPID()
	dir := t.TempDir()
	binary, stateFile := filepath.Join(dir, "input-fixture"), filepath.Join(dir, "state.json")
	if out, err := exec.Command("clang", "-fobjc-arc", "-framework", "Cocoa", "testdata/window_input.m", "-o", binary).CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v: %s", err, out)
	}
	cmd := exec.Command(binary, stateFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	read := func() inputFixtureState {
		var s inputFixtureState
		b, _ := os.ReadFile(stateFile)
		_ = json.Unmarshal(b, &s)
		return s
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(read().Windows) != 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	s := read()
	if len(s.Windows) != 2 {
		t.Fatal("fixture did not create windows")
	}
	time.Sleep(200 * time.Millisecond)
	if got := frontPID(); got != front {
		t.Fatalf("fixture changed foreground: %d -> %d", front, got)
	}
	d := newDarwinWindowInput()
	defer d.Close()
	var getLocation func(uintptr) cgPoint
	var eventCount func(int32, uint32) uint32
	purego.RegisterLibFunc(&getLocation, CoreGraphics, "CGEventGetLocation")
	purego.RegisterLibFunc(&eventCount, CoreGraphics, "CGEventSourceCounterForEventType")
	cursor := func() cgPoint {
		e := cgEventCreateBlank(0)
		defer CFRelease(e)
		return getLocation(e)
	}
	movements := func() uint64 {
		var n uint64
		for _, kind := range []uint32{5, 6, 7, 27} {
			n += uint64(eventCount(1, kind))
		}
		return n
	}
	stableCursorChecks := 0
	w := s.Windows[1]
	d.SetWindow(WindowInfo{ID: strconv.Itoa(w.ID), PID: s.PID, X: w.X, Y: w.Y, Width: w.Width, Height: w.Height})
	send := func(ev InputEvent) {
		t.Helper()
		beforeMoves := movements()
		beforeCursor := cursor()
		d.Send(ev)
		time.Sleep(80 * time.Millisecond)
		if got := frontPID(); got != front {
			t.Fatalf("%s changed foreground: %d -> %d", ev.Type, front, got)
		}
		got := cursor()
		// The test may run while the user continues moving their mouse.
		// Compare only samples with no intervening HID movement.
		if movements() == beforeMoves {
			stableCursorChecks++
			if got != beforeCursor {
				t.Fatalf("%s moved physical cursor: %+v -> %+v", ev.Type, beforeCursor, got)
			}
		}
	}
	for _, ev := range []InputEvent{
		{Type: "move", X: 0.5, Y: 0.5},
		{Type: "click", Button: 1},
		{Type: "text", Text: "portrait 后台"},
	} {
		send(ev)
	}
	s = read()
	if s.Windows[1].Text != "portrait 后台" || s.Windows[0].Text != "" {
		t.Fatalf("input went to wrong window or was dropped: %+v", s)
	}
	// A second session for the same process must not type into the first
	// session's window, even without a preceding click.
	w0 := s.Windows[0]
	other := newDarwinWindowInput()
	defer other.Close()
	other.SetWindow(WindowInfo{ID: strconv.Itoa(w0.ID), PID: s.PID, X: w0.X, Y: w0.Y, Width: w0.Width, Height: w0.Height})
	other.Send(InputEvent{Type: "text", Text: "other window"})
	for _, ev := range []InputEvent{
		{Type: "key", Usage: 0x28, Down: true},
		{Type: "key", Usage: 0x28},
		{Type: "down", Button: 1},
		{Type: "moveRel", DX: 12, DY: 6},
		{Type: "up", Button: 1},
		{Type: "wheel", DY: -120},
	} {
		send(ev)
	}
	s = read()
	if s.Windows[0].Text != "other window" || s.Windows[1].Text != "portrait 后台\n" {
		t.Fatalf("concurrent windows lost isolation: %+v", s)
	}
	for _, kind := range []int{1, 2, 6, 10, 11, 22} {
		found := false
		for _, event := range s.Events {
			if event.Type == kind && event.Window == w.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("target window never received event type %d: %+v", kind, s.Events)
		}
	}
	if stableCursorChecks == 0 {
		t.Fatal("no idle HID samples; rerun to verify cursor isolation")
	}
	t.Logf("verified background routing and %d stable cursor samples", stableCursorChecks)
}
