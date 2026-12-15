//go:build darwin && !android && !ios

package screen

import (
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

var (
	windowFocusOnce sync.Once
	// AppKit routes keys through the application's main/key window, even
	// when an event carries a different windowNumber. Serialize selecting
	// that window and posting keys across fusion sessions.
	windowKeyboardMu      sync.Mutex
	axCreateApplication   func(int32) uintptr
	axCopyAttribute       func(uintptr, uintptr, *uintptr) int32
	axSetAttribute        func(uintptr, uintptr, uintptr) int32
	axGetWindow           func(uintptr, *uint32) int32
	axSetMessagingTimeout func(uintptr, float32) int32
	windowFocusAvailable  bool
	windowKeyboardTargets = make(map[int32]windowKeyboardTarget)
)

type windowKeyboardTarget struct {
	window int64
	posted time.Time
}

// CGEventPostToPid enqueues asynchronously. A different document must not
// become main while AppKit is still consuming the preceding key batch. This
// settling interval applies only when switching documents in the same app;
// ordinary typing in a window is not throttled. Busy/unresponsive apps remain
// best-effort because macOS does not acknowledge consumption of posted events.
const windowKeyboardSettle = 50 * time.Millisecond

func loadWindowFocus() {
	lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return
	}
	// The window-ID bridge is private. Resolve it defensively so a future
	// macOS version can disable keyboard routing instead of crashing or
	// typing into the wrong window. No title/position matching is safe here.
	for _, symbol := range []string{"AXUIElementCreateApplication", "AXUIElementCopyAttributeValue", "AXUIElementSetAttributeValue", "_AXUIElementGetWindow", "AXUIElementSetMessagingTimeout"} {
		if !HasSym(lib, symbol) {
			return
		}
	}
	purego.RegisterLibFunc(&axCreateApplication, lib, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&axCopyAttribute, lib, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&axSetAttribute, lib, "AXUIElementSetAttributeValue")
	purego.RegisterLibFunc(&axGetWindow, lib, "_AXUIElementGetWindow")
	purego.RegisterLibFunc(&axSetMessagingTimeout, lib, "AXUIElementSetMessagingTimeout")
	windowFocusAvailable = true
}

// prepareWindowKeyboard selects a document window within its application.
// AXMain is defined for inactive applications too; unlike AXFrontmost, AXRaise
// or NSRunningApplication.activate, it does not request foreground activation.
// Some apps do not implement writable AXMain. In that case do not send keys,
// since CGEventPostToPid alone could deliver them to another document.
func prepareWindowKeyboard(pid int32, window int64) bool {
	windowFocusOnce.Do(loadWindowFocus)
	if !windowFocusAvailable {
		return false
	}
	now := time.Now()
	for p, target := range windowKeyboardTargets {
		if now.Sub(target.posted) >= windowKeyboardSettle {
			delete(windowKeyboardTargets, p)
		}
	}
	if target, ok := windowKeyboardTargets[pid]; ok && target.window != window {
		time.Sleep(max(0, windowKeyboardSettle-time.Since(target.posted)))
	}
	app := axCreateApplication(pid)
	if app == 0 {
		return false
	}
	defer CFRelease(app)
	_ = axSetMessagingTimeout(app, 0.25)
	attr := String("AXWindows")
	defer CFRelease(attr)
	var windows uintptr
	if axCopyAttribute(app, attr, &windows) != 0 || windows == 0 {
		return false
	}
	defer CFRelease(windows)
	for i := 0; i < CFArrayGetCount(windows); i++ {
		w := CFArrayGetValueAtIndex(windows, i)
		var wid uint32
		if axGetWindow(w, &wid) == 0 && int64(wid) == window {
			main := String("AXMain")
			defer CFRelease(main)
			// Reassert even when AXMain already reads true: a background
			// mouse event may have changed AppKit's key window without
			// changing its main document window.
			if axSetAttribute(w, main, KCFBooleanTrue) != 0 {
				return false
			}
			windowKeyboardTargets[pid] = windowKeyboardTarget{window: window, posted: time.Now()}
			return true
		}
	}
	return false
}
