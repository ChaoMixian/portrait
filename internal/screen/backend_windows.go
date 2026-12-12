//go:build windows

package screen

import (
	"context"
	"errors"
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	modGdi32                = windows.NewLazySystemDLL("gdi32.dll")
	procGetSystemMetrics    = modUser32.NewProc("GetSystemMetrics")
	procGetDC               = modUser32.NewProc("GetDC")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")
	procSetCursorPos        = modUser32.NewProc("SetCursorPos")
	procMouseEvent          = modUser32.NewProc("mouse_event")
	procKeybdEvent          = modUser32.NewProc("keybd_event")
	procCreateCompatibleDC  = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC            = modGdi32.NewProc("DeleteDC")
	procCreateCompatibleBmp = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject        = modGdi32.NewProc("SelectObject")
	procDeleteObject        = modGdi32.NewProc("DeleteObject")
	procBitBlt              = modGdi32.NewProc("BitBlt")
	procGetDIBits           = modGdi32.NewProc("GetDIBits")
)

const (
	smCXScreen         = 0
	smCYScreen         = 1
	srccopy            = 0x00CC0020
	biRGB              = 0
	dibRGBColors       = 0
	mouseEventLeftDown = 0x0002
	mouseEventLeftUp   = 0x0004
	mouseEventRightDn  = 0x0008
	mouseEventRightUp  = 0x0010
	mouseEventMidDn    = 0x0020
	mouseEventMidUp    = 0x0040
	mouseEventWheel    = 0x0800
	keyEventKeyUp      = 0x0002
)

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

// Available reports that Windows GDI screen capture is available.
func Available() bool { return true }

type windowsBackend struct{}

func newPlatformBackend() (Backend, error) { return &windowsBackend{}, nil }

func (b *windowsBackend) Name() string         { return "win32-gdi" }
func (b *windowsBackend) InputSupported() bool { return true }

func (b *windowsBackend) Capture(_ context.Context, req Request) ([]byte, int, int, error) {
	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	width, height := int(w), int(h)
	if width <= 0 || height <= 0 {
		return nil, 0, 0, errors.New("screen: no active Windows display")
	}
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, 0, 0, errors.New("screen: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, 0, 0, errors.New("screen: CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hBitmap, _, _ := procCreateCompatibleBmp.Call(hdcScreen, uintptr(width), uintptr(height))
	if hBitmap == 0 {
		return nil, 0, 0, errors.New("screen: CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hBitmap)

	oldObj, _, _ := procSelectObject.Call(hdcMem, hBitmap)
	defer procSelectObject.Call(hdcMem, oldObj)

	ret, _, _ := procBitBlt.Call(hdcMem, 0, 0, uintptr(width), uintptr(height), hdcScreen, 0, 0, srccopy)
	if ret == 0 {
		return nil, 0, 0, errors.New("screen: BitBlt failed")
	}

	hdr := bitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth:       int32(width),
		biHeight:      -int32(height),
		biPlanes:      1,
		biBitCount:    32,
		biCompression: biRGB,
	}
	raw := make([]byte, width*height*4)
	lines, _, _ := procGetDIBits.Call(
		hdcMem,
		hBitmap,
		0,
		uintptr(height),
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(unsafe.Pointer(&hdr)),
		dibRGBColors,
	)
	if lines == 0 {
		return nil, 0, 0, errors.New("screen: GetDIBits failed")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(raw); i += 4 {
		img.Pix[i] = raw[i+2]
		img.Pix[i+1] = raw[i+1]
		img.Pix[i+2] = raw[i]
		img.Pix[i+3] = 255
	}
	return encodeImageJPEG(img, req.MaxWidth, req.Quality)
}

func (b *windowsBackend) SendInput(_ context.Context, ev InputEvent, width, height int) error {
	x := clampCoord(ev.X, width)
	y := clampCoord(ev.Y, height)
	switch ev.Type {
	case "move":
		procSetCursorPos.Call(uintptr(x), uintptr(y))
	case "click":
		procSetCursorPos.Call(uintptr(x), uintptr(y))
		down, up := uintptr(mouseEventLeftDown), uintptr(mouseEventLeftUp)
		if ev.Button == 3 {
			down, up = mouseEventRightDn, mouseEventRightUp
		} else if ev.Button == 2 {
			down, up = mouseEventMidDn, mouseEventMidUp
		}
		clicks := 1
		if ev.Double {
			clicks = 2
		}
		for range clicks {
			procMouseEvent.Call(down, 0, 0, 0, 0)
			procMouseEvent.Call(up, 0, 0, 0, 0)
		}
	case "wheel":
		procSetCursorPos.Call(uintptr(x), uintptr(y))
		delta := int32(ev.DY * 120)
		procMouseEvent.Call(mouseEventWheel, 0, 0, uintptr(uint32(delta)), 0)
	case "key":
		vk := mapWindowsVK(ev.Key)
		if vk == 0 {
			return nil
		}
		procKeybdEvent.Call(uintptr(vk), 0, 0, 0)
		procKeybdEvent.Call(uintptr(vk), 0, keyEventKeyUp, 0)
	}
	return nil
}

func mapWindowsVK(key string) byte {
	switch key {
	case "Backspace":
		return 0x08
	case "Tab":
		return 0x09
	case "Enter":
		return 0x0D
	case "Escape":
		return 0x1B
	case " ":
		return 0x20
	case "PageUp":
		return 0x21
	case "PageDown":
		return 0x22
	case "End":
		return 0x23
	case "Home":
		return 0x24
	case "ArrowLeft":
		return 0x25
	case "ArrowUp":
		return 0x26
	case "ArrowRight":
		return 0x27
	case "ArrowDown":
		return 0x28
	case "Delete":
		return 0x2E
	default:
		if len(key) == 1 {
			ch := key[0]
			if ch >= 'a' && ch <= 'z' {
				return ch - 'a' + 'A'
			}
			if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
				return ch
			}
		}
		return 0
	}
}
