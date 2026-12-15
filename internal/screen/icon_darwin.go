//go:build (darwin) && !android && !ios

package screen

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var (
	appKitOnce   sync.Once
	appKitErr    error
	darwinIconMu sync.Mutex
)

func ensureAppKit() error {
	appKitOnce.Do(func() {
		_, appKitErr = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	})
	return appKitErr
}

func nsString(s string) objc.ID {
	if s == "" {
		return 0
	}
	b := append([]byte(s), 0)
	id := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), &b[0])
	runtime.KeepAlive(b)
	return id
}

// withAutoreleasePool binds the goroutine to a single OS thread so Objective-C's
// thread-local autorelease pool is always drained on the thread that created it.
func withAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	if pool != 0 {
		defer pool.Send(sel("drain"))
	}
	fn()
}

func platformAppIcon(appID, appPath, _ string) ([]byte, string, error) {
	if err := ensureAppKit(); err != nil {
		return nil, "", err
	}
	var out []byte
	var retErr error

	darwinIconMu.Lock()
	defer darwinIconMu.Unlock()

	withAutoreleasePool(func() {
		ws := objc.ID(objc.GetClass("NSWorkspace")).Send(sel("sharedWorkspace"))
		if ws == 0 {
			retErr = errors.New("screen: NSWorkspace unavailable")
			return
		}

		target := strings.TrimSpace(appPath)
		if target == "" && strings.TrimSpace(appID) != "" {
			// Resolve bundle identifier (e.g. from running window) to .app path.
			url := ws.Send(sel("URLForApplicationWithBundleIdentifier:"), nsString(strings.TrimSpace(appID)))
			if url != 0 {
				target = goString(url.Send(sel("path")))
			}
		}
		if target == "" {
			retErr = errors.New("screen: app path is required")
			return
		}
		if _, err := os.Stat(target); err != nil {
			retErr = err
			return
		}

		img := ws.Send(sel("iconForFile:"), nsString(target))
		if img == 0 {
			retErr = errors.New("screen: icon not found")
			return
		}

		// Ask NSImage for a compact 64x64 CGImage representation (AppKit picks the
		// closest mip level automatically for both .icns and Assets.car icons).
		rect := cgRect{Origin: cgPoint{X: 0, Y: 0}, Size: struct{ W, H float64 }{W: 64, H: 64}}
		cgImg := objc.Send[uintptr](img, sel("CGImageForProposedRect:context:hints:"), &rect, objc.ID(0), objc.ID(0))
		runtime.KeepAlive(&rect)
		var rep objc.ID
		if cgImg != 0 {
			rep = objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("alloc")).Send(sel("initWithCGImage:"), cgImg)
			if rep != 0 {
				defer rep.Send(sel("release"))
			}
		}
		if rep == 0 {
			tiff := img.Send(sel("TIFFRepresentation"))
			if tiff == 0 {
				retErr = errors.New("screen: icon rasterization failed")
				return
			}
			rep = objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("imageRepWithData:"), tiff)
			if rep == 0 {
				retErr = errors.New("screen: bitmap rep failed")
				return
			}
		}

		// NSBitmapImageFileTypePNG = 4
		pngData := rep.Send(sel("representationUsingType:properties:"), uint(4), objc.ID(0))
		if pngData == 0 {
			retErr = errors.New("screen: png encode failed")
			return
		}
		length := objc.Send[uint](pngData, sel("length"))
		ptr := objc.Send[uintptr](pngData, sel("bytes"))
		if length == 0 || ptr == 0 || length > 2<<20 {
			retErr = errors.New("screen: invalid icon png")
			return
		}
		out = make([]byte, length)
		copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), length))
	})
	if retErr != nil {
		return nil, "", retErr
	}
	return out, "image/png", nil
}
