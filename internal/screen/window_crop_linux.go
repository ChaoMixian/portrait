//go:build (linux && !android && (amd64 || arm64)) && !android && !ios

package screen

import (
	"errors"
	"os/exec"
	"time"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"

	"portrait/internal/screen/wayland"
)

type linuxWindowCropper struct {
	buf capture.DMABuf
}

func newWindowCropper(_ *display.Source) windowCropper {
	return &linuxWindowCropper{}
}

func (c *linuxWindowCropper) Crop(frame capture.Frame, x, y, w, h int) (capture.Frame, bool) {
	if c == nil || frame.Surface == 0 || w < 2 || h < 2 {
		return frame, false
	}
	src := capture.DMABufOf(frame.Surface)
	if src == nil || !src.HasCPU() || src.Planes != 1 {
		return frame, false
	}
	pitch := int(src.Pitches[0])
	if pitch <= 0 || x < 0 || y < 0 || x+w > src.Width || y+h > src.Height {
		return frame, false
	}
	bpp := 4
	offset := uintptr(y*pitch + x*bpp)
	c.buf = *src
	c.buf.Width = w
	c.buf.Height = h
	c.buf.FDs = [4]int32{}
	c.buf.Offsets = [4]uint32{}
	c.buf.Memory = false
	c.buf.CPU[0] = unsafe.Add(src.CPU[0], offset)
	out := frame
	out.Surface = c.buf.Handle()
	out.Width = w
	out.Height = h
	out.Dirty = nil
	return out, true
}

func (c *linuxWindowCropper) Close() {}

// openWindowSource captures the window itself through the compositor's
// ext-image-copy-capture when it offers toplevel sources; nil falls back
// to cropping the desktop stream (X11).
func openWindowSource(win WindowInfo, fps int) (*display.Source, error) {
	desk := waylandDesktop()
	if desk == nil || !desk.Caps().Capture {
		return nil, nil
	}
	src, err := desk.CaptureWindow(win.ID, fps)
	if err != nil {
		return nil, err
	}
	w, h := src.Size()
	return &display.Source{
		Source: src,
		Display: capture.Display{
			ID: "window", Name: win.Title,
			X: win.X, Y: win.Y, Width: w, Height: h, Refresh: 60,
		},
	}, nil
}

// activatePlatformWindow focuses win; false means the desktop refused,
// which on Wayland is how a locked session shows.
func activatePlatformWindow(win WindowInfo) bool {
	if win.ID == "" {
		return true
	}
	if desk := waylandDesktop(); desk != nil {
		return !errors.Is(desk.Activate(win.ID, 250*time.Millisecond), wayland.ErrNotFocused)
	}
	wmctrlPath, err := exec.LookPath("wmctrl")
	if err != nil {
		return true
	}
	env := detectLinuxDisplay()
	cmd := exec.Command(wmctrlPath, "-i", "-a", win.ID)
	cmd.Env = env.cmdEnv()
	_ = cmd.Run()
	return true
}
