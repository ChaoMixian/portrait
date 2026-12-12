//go:build darwin

package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"strings"
)

// Available reports whether this macOS host can capture its screen.
func Available() bool {
	_, err := exec.LookPath("screencapture")
	return err == nil
}

type darwinBackend struct {
	hasOsascript bool
}

func newPlatformBackend() (Backend, error) {
	if !Available() {
		return nil, errors.New("screen: screencapture is unavailable")
	}
	_, osaErr := exec.LookPath("osascript")
	return &darwinBackend{hasOsascript: osaErr == nil}, nil
}

func (b *darwinBackend) Name() string         { return "screencapture" }
func (b *darwinBackend) InputSupported() bool { return b.hasOsascript }

func (b *darwinBackend) Capture(ctx context.Context, req Request) ([]byte, int, int, error) {
	tmp, err := os.CreateTemp("", "portrait-screen-*.jpg")
	if err != nil {
		return nil, 0, 0, err
	}
	path := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(path)

	cmd := exec.CommandContext(ctx, "screencapture", "-x", "-t", "jpg", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return nil, 0, 0, fmtErr("macOS 抓屏失败（请在「系统设置 → 隐私与安全性 → 录屏」授权 Portrait）: %s", msg)
		}
		return nil, 0, 0, fmtErr("macOS 抓屏失败（请在「系统设置 → 隐私与安全性 → 录屏」授权 Portrait）: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil, 0, 0, errors.New("macOS 抓屏返回空画面，请确认已开启录屏权限")
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeImageJPEG(img, req.MaxWidth, req.Quality)
}

func (b *darwinBackend) SendInput(ctx context.Context, ev InputEvent, width, height int) error {
	if !b.hasOsascript {
		return nil
	}
	x := clampCoord(ev.X, width)
	y := clampCoord(ev.Y, height)
	switch ev.Type {
	case "move":
		return runJXA(ctx, fmt.Sprintf(`ObjC.import("CoreGraphics");
var pt = $.CGPointMake(%d, %d);
var e = $.CGEventCreateMouseEvent(null, $.kCGEventMouseMoved, pt, $.kCGMouseButtonLeft);
$.CGEventPost($.kCGHIDEventTap, e);`, x, y))
	case "click":
		down, up, btn := "$.kCGEventLeftMouseDown", "$.kCGEventLeftMouseUp", "$.kCGMouseButtonLeft"
		if ev.Button == 3 {
			down, up, btn = "$.kCGEventRightMouseDown", "$.kCGEventRightMouseUp", "$.kCGMouseButtonRight"
		} else if ev.Button == 2 {
			down, up, btn = "$.kCGEventOtherMouseDown", "$.kCGEventOtherMouseUp", "$.kCGMouseButtonCenter"
		}
		clicks := 1
		if ev.Double {
			clicks = 2
		}
		return runJXA(ctx, fmt.Sprintf(`ObjC.import("CoreGraphics");
var pt = $.CGPointMake(%d, %d);
for (var i = 1; i <= %d; i++) {
  var d = $.CGEventCreateMouseEvent(null, %s, pt, %s);
  $.CGEventSetIntegerValueField(d, $.kCGMouseEventClickState, i);
  $.CGEventPost($.kCGHIDEventTap, d);
  var u = $.CGEventCreateMouseEvent(null, %s, pt, %s);
  $.CGEventSetIntegerValueField(u, $.kCGMouseEventClickState, i);
  $.CGEventPost($.kCGHIDEventTap, u);
}`, x, y, clicks, down, btn, up, btn))
	case "wheel":
		return runJXA(ctx, fmt.Sprintf(`ObjC.import("CoreGraphics");
var e = $.CGEventCreateScrollWheelEvent(null, $.kCGScrollEventUnitLine, 1, %d);
$.CGEventPost($.kCGHIDEventTap, e);`, ev.DY))
	case "text":
		if ev.Text == "" {
			return nil
		}
		escaped := strings.ReplaceAll(strings.ReplaceAll(ev.Text, `\`, `\\`), `"`, `\"`)
		return exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)).Run()
	case "key":
		return darwinKey(ctx, ev)
	}
	return nil
}

func runJXA(ctx context.Context, script string) error {
	return exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Run()
}

var darwinKeyCodes = map[string]int{
	"Enter":      36,
	"Tab":        48,
	"Space":      49,
	" ":          49,
	"Backspace":  51,
	"Escape":     53,
	"Delete":     117,
	"ArrowLeft":  123,
	"ArrowRight": 124,
	"ArrowDown":  125,
	"ArrowUp":    126,
	"Home":       115,
	"End":        119,
	"PageUp":     116,
	"PageDown":   121,
}

func darwinKey(ctx context.Context, ev InputEvent) error {
	var mods []string
	if ev.Meta {
		mods = append(mods, "command down")
	}
	if ev.Ctrl {
		mods = append(mods, "control down")
	}
	if ev.Alt {
		mods = append(mods, "option down")
	}
	if ev.Shift {
		mods = append(mods, "shift down")
	}
	using := ""
	if len(mods) > 0 {
		using = " using {" + strings.Join(mods, ", ") + "}"
	}
	if code, ok := darwinKeyCodes[ev.Key]; ok {
		return exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf(`tell application "System Events" to key code %d%s`, code, using)).Run()
	}
	if len(ev.Key) == 1 {
		escaped := strings.ReplaceAll(strings.ReplaceAll(ev.Key, `\`, `\\`), `"`, `\"`)
		return exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf(`tell application "System Events" to keystroke "%s"%s`, escaped, using)).Run()
	}
	return nil
}
