//go:build !android && !ios

package screen

import (
	"context"
	"errors"
	"strings"
	"sync"

	pinput "github.com/planckdotgg/planck/pkg/input"
)

// inputSink maps the WebUI's JSON input events onto Planck's HID-based
// injector. Planck keeps held state, injects drags and key-up events, and
// releases everything when a session ends.
type inputSink struct {
	inj    pinput.Injector
	injErr error
	held   pinput.Held
	// textFn injects UTF-8 text (IME / composed strings) that HID keycodes
	// cannot express directly.
	textFn func(context.Context, string) error
	// moveAbs replaces Planck's absolute move when a backend maps the
	// streamed display or window onto desktop coordinates (macOS).
	moveAbs func(x, y float64, left, right, middle bool) error
	// onActivate focuses the target window/application before delivering a
	// click in single-window fusion mode.
	onActivate func()
	target     DisplayInfo
	buttons    [6]bool

	mu sync.Mutex
}

func newInputSink(textFn func(context.Context, string) error) *inputSink {
	inj, err := pinput.NewInjector()
	return &inputSink{inj: inj, injErr: err, textFn: textFn}
}

func (s *inputSink) Supported() bool {
	if s == nil {
		return false
	}
	return s.inj != nil
}

func (s *inputSink) Err() error {
	if s == nil {
		return errors.New("screen: no input injector")
	}
	return s.injErr
}

func (s *inputSink) SetTarget(display DisplayInfo, desktopX, desktopY, desktopW, desktopH int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.target = display
	s.mu.Unlock()
	if s.inj == nil {
		return
	}
	targeter, ok := s.inj.(pinput.Targeter)
	if !ok {
		return
	}
	rect := pinput.Rect{X: display.X, Y: display.Y, W: display.Width, H: display.Height}
	if rect.W <= 0 || rect.H <= 0 {
		rect = pinput.Rect{W: display.Width, H: display.Height}
	}
	targeter.SetTarget(rect, pinput.Rect{X: desktopX, Y: desktopY, W: desktopW, H: desktopH})
}

func (s *inputSink) Send(ctx context.Context, ev InputEvent, width, height int) error {
	if s == nil {
		return nil
	}
	if s.inj == nil {
		return nil
	}
	// Focusing the target window calls back into the backend, which may in
	// turn retarget this sink; it must run before s.mu is taken.
	activates := ev.Type == "down" || ev.Type == "click" || ev.Type == "text" && ev.Text != ""
	if activates && s.onActivate != nil {
		s.onActivate()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	switch ev.Type {
	case "text":
		if s.textFn != nil && ev.Text != "" {
			return s.textFn(ctx, ev.Text)
		}
		return nil
	case "move", "moveRel":
		if ev.Type == "move" && s.moveAbs != nil && s.target.Width > 0 && s.target.Height > 0 {
			x := float64(s.target.X) + ev.X*float64(s.target.Width-1)
			y := float64(s.target.Y) + ev.Y*float64(s.target.Height-1)
			return s.moveAbs(x, y, s.buttons[pinput.ButtonLeft], s.buttons[pinput.ButtonRight], s.buttons[pinput.ButtonMiddle])
		}
		var event pinput.Event
		if ev.Type == "moveRel" {
			event = pinput.Event{Type: pinput.TypeMouseMoveRel, MouseRel: pinput.MouseMoveRel{
				DX: clampInt16(ev.DX), DY: clampInt16(ev.DY),
			}}
		} else {
			event = pinput.Event{Type: pinput.TypeMouseMoveAbs, MouseAbs: pinput.MouseMoveAbs{
				X: normAxis(ev.X), Y: normAxis(ev.Y),
			}}
		}
		return s.inject(event)
	case "down", "up", "click", "button":
		button := planckButton(ev.Button)
		pressed := ev.Down
		switch ev.Type {
		case "down":
			pressed = true
		case "up":
			pressed = false
		}
		if ev.Type == "click" {
			if err := s.inject(pinput.Event{Type: pinput.TypeMouseButton, Button: pinput.MouseButton{Button: button, Pressed: true}}); err != nil {
				return err
			}
			if err := s.inject(pinput.Event{Type: pinput.TypeMouseButton, Button: pinput.MouseButton{Button: button}}); err != nil {
				return err
			}
			if ev.Double {
				if err := s.inject(pinput.Event{Type: pinput.TypeMouseButton, Button: pinput.MouseButton{Button: button, Pressed: true}}); err != nil {
					return err
				}
				return s.inject(pinput.Event{Type: pinput.TypeMouseButton, Button: pinput.MouseButton{Button: button}})
			}
			return nil
		}
		s.buttons[button] = pressed
		return s.inject(pinput.Event{Type: pinput.TypeMouseButton, Button: pinput.MouseButton{Button: button, Pressed: pressed}})
	case "wheel":
		dx, dy := int16(clampInt(ev.DX, -32768, 32767)), int16(clampInt(ev.DY, -32768, 32767))
		// Older clients sent scroll lines rather than wheel notches.
		if dx != 0 && absInt(int(dx)) < pinput.WheelNotch {
			dx *= pinput.WheelNotch
		}
		if dy != 0 && absInt(int(dy)) < pinput.WheelNotch {
			dy *= pinput.WheelNotch
		}
		return s.inject(pinput.Event{Type: pinput.TypeMouseWheel, Wheel: pinput.MouseWheel{DX: dx, DY: dy}})
	case "key":
		usage := ev.Usage
		if usage == 0 {
			usage = keyUsage(ev.Key)
		}
		if usage == 0 {
			return nil
		}
		mods := ev.Mods
		if mods == 0 {
			mods = legacyModifiers(ev)
		}
		pressed := ev.Down
		if ev.Usage == 0 && ev.Key != "" && !ev.Down {
			// Older clients sent one event per key press.
			pressed = true
		}
		if err := s.inject(pinput.Event{Type: pinput.TypeKey, Key: pinput.KeyEvent{
			Usage: usage, Pressed: pressed, Modifiers: mods, SystemKeyCapture: ev.System,
		}}); err != nil {
			return err
		}
		if ev.Usage == 0 && ev.Key != "" && !ev.Down {
			return s.inject(pinput.Event{Type: pinput.TypeKey, Key: pinput.KeyEvent{
				Usage: usage, Pressed: false, Modifiers: mods, SystemKeyCapture: ev.System,
			}})
		}
		return nil
	case "gamepad":
		return s.inject(pinput.Event{Type: pinput.TypeGamepad, Gamepad: pinput.GamepadState{
			Index: ev.Index, Buttons: ev.Buttons,
			LeftTrigger: ev.LT, RightTrigger: ev.RT,
			LeftX: ev.LX, LeftY: ev.LY, RightX: ev.RX, RightY: ev.RY,
		}})
	}
	return nil
}

func (s *inputSink) inject(ev pinput.Event) error {
	s.held.Note(ev)
	return s.inj.Inject(ev)
}

func (s *inputSink) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inj == nil {
		return nil
	}
	for _, ev := range s.held.Release() {
		_ = s.inj.Inject(ev)
	}
	err := s.inj.Close()
	s.inj = nil
	return err
}

func planckButton(button int) pinput.Button {
	switch button {
	case 2:
		return pinput.ButtonMiddle
	case 3:
		return pinput.ButtonRight
	case 4:
		return pinput.ButtonX1
	case 5:
		return pinput.ButtonX2
	}
	return pinput.ButtonLeft
}

func normAxis(v float64) uint16 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 65535
	}
	return uint16(v*65535 + 0.5)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt16(v int) int16 { return int16(clampInt(v, -32768, 32767)) }

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func legacyModifiers(ev InputEvent) uint8 {
	var mods uint8
	if ev.Ctrl {
		mods |= pinput.ModLeftControl
	}
	if ev.Shift {
		mods |= pinput.ModLeftShift
	}
	if ev.Alt {
		mods |= pinput.ModLeftAlt
	}
	if ev.Meta {
		mods |= pinput.ModLeftGUI
	}
	return mods
}

func keyUsage(key string) uint16 {
	switch key {
	case "ArrowLeft":
		key = "Left"
	case "ArrowRight":
		key = "Right"
	case "ArrowUp":
		key = "Up"
	case "ArrowDown":
		key = "Down"
	case "Control":
		key = "LeftControl"
	case "Shift":
		key = "LeftShift"
	case "Alt":
		key = "LeftAlt"
	case "Meta":
		key = "LeftGUI"
	}
	if usage, ok := pinput.KeyByName(key); ok {
		return usage
	}
	if len(key) == 1 {
		switch key {
		case ";":
			return pinput.KeySemicolon
		case "'":
			return pinput.KeyQuote
		case "`":
			return pinput.KeyGrave
		case ",":
			return pinput.KeyComma
		case ".":
			return pinput.KeyPeriod
		case "/":
			return pinput.KeySlash
		case "[":
			return pinput.KeyLeftBracket
		case "]":
			return pinput.KeyRightBracket
		case `\`:
			return pinput.KeyBackslash
		case "-":
			return pinput.KeyMinus
		case "=":
			return pinput.KeyEqual
		case " ":
			return pinput.KeySpace
		}
	}
	return 0
}

func inputKeyName(usage uint16) string {
	name := pinput.KeyName(usage)
	switch name {
	case "Left":
		return "ArrowLeft"
	case "Right":
		return "ArrowRight"
	case "Up":
		return "ArrowUp"
	case "Down":
		return "ArrowDown"
	case "Space":
		return " "
	}
	return name
}

func inputErrorText(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if strings.Contains(text, "Accessibility") {
		return "screen: Accessibility permission required for remote input"
	}
	return text
}
