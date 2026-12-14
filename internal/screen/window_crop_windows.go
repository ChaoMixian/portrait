//go:build windows

package screen

import (
	"strconv"
	"syscall"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"
)

var (
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procShowWindow          = modUser32.NewProc("ShowWindow")
	procIsIconic            = modUser32.NewProc("IsIconic")
)

const swRestore = 9

type d3d11Box struct {
	Left, Top, Front, Right, Bottom, Back uint32
}

type d3d11Texture2DDesc struct {
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleCount    uint32
	SampleQuality  uint32
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

func comCall(obj uintptr, slot uintptr, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + slot*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

type d3d11WindowCropper struct {
	dev   uintptr
	ctx   uintptr
	tex   uintptr
	w, h  uint32
	dxFmt uint32
}

func newWindowCropper(src *display.Source) windowCropper {
	if src == nil || src.Device.Handle == 0 {
		return nil
	}
	var ctx uintptr
	comCall(src.Device.Handle, 40, uintptr(unsafe.Pointer(&ctx)))
	if ctx == 0 {
		return nil
	}
	return &d3d11WindowCropper{dev: src.Device.Handle, ctx: ctx}
}

func (c *d3d11WindowCropper) Crop(frame capture.Frame, x, y, w, h int) (capture.Frame, bool) {
	if c == nil || c.dev == 0 || c.ctx == 0 || frame.Surface == 0 {
		return frame, false
	}
	if w < 2 || h < 2 {
		return frame, false
	}
	var srcDesc d3d11Texture2DDesc
	comCall(frame.Surface, 10, uintptr(unsafe.Pointer(&srcDesc)))
	if srcDesc.Format == 0 {
		return frame, false
	}
	uw, uh := uint32(w), uint32(h)
	if c.tex == 0 || c.w != uw || c.h != uh || c.dxFmt != srcDesc.Format {
		if c.tex != 0 {
			comRelease(c.tex)
			c.tex = 0
		}
		desc := d3d11Texture2DDesc{
			Width:         uw,
			Height:        uh,
			MipLevels:     1,
			ArraySize:     1,
			Format:        srcDesc.Format,
			SampleCount:   1,
			SampleQuality: 0,
			Usage:         0,
				BindFlags:     srcDesc.BindFlags | d3d11BindShaderResource,
		}
		var tex uintptr
		hr := comCall(c.dev, 5, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&tex)))
		if int32(hr) < 0 || tex == 0 {
			return frame, false
		}
		c.tex, c.w, c.h, c.dxFmt = tex, uw, uh, srcDesc.Format
	}
	box := d3d11Box{
		Left:   uint32(x),
		Top:    uint32(y),
		Front:  0,
		Right:  uint32(x + w),
		Bottom: uint32(y + h),
		Back:   1,
	}
	comCall(c.ctx, 46, c.tex, 0, 0, 0, 0, frame.Surface, 0, uintptr(unsafe.Pointer(&box)))
	out := frame
	out.Surface = c.tex
	out.Width = w
	out.Height = h
	out.Dirty = nil
	return out, true
}

func (c *d3d11WindowCropper) Close() {
	if c == nil {
		return
	}
	if c.tex != 0 {
		comRelease(c.tex)
		c.tex = 0
	}
	if c.ctx != 0 {
		comRelease(c.ctx)
		c.ctx = 0
	}
}

// openWindowSource has no native per-window path yet: windows are cropped
// from the duplicated desktop.
func openWindowSource(WindowInfo, int) (*display.Source, error) { return nil, nil }

func activatePlatformWindow(win WindowInfo) bool {
	hwnd, err := strconv.ParseUint(win.ID, 10, 64)
	if err != nil || hwnd == 0 {
		return true
	}
	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 {
		procShowWindow.Call(uintptr(hwnd), swRestore)
	}
	procSetForegroundWindow.Call(uintptr(hwnd))
	return true
}
