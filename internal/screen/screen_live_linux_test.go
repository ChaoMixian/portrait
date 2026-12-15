//go:build (linux) && !android && !ios

package screen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/encode"
	"github.com/planckdotgg/planck/pkg/encode/all"
	"testing"
	"time"
)

func TestLiveLinuxAttach(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to inspect the graphical session")
	}
	env := detectLinuxDisplay()
	env.attachGraphicalSession()
	displays, err := platformDisplays()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("WAYLAND_DISPLAY=%q DISPLAY=%q displays=%+v",
		os.Getenv("WAYLAND_DISPLAY"), os.Getenv("DISPLAY"), displays)
}

func TestLiveLinuxWaylandWindows(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to inspect the compositor's windows")
	}
	desk := waylandDesktop()
	if desk == nil {
		t.Skip("no Wayland compositor with ext-foreign-toplevel-list")
	}
	t.Logf("caps=%+v", desk.Caps())
	windows, _ := platformWindows()
	for _, w := range windows {
		t.Logf("window %q app=%q bundle=%q title=%q rect=%d,%d %dx%d onscreen=%v",
			w.ID, w.App, w.BundleID, w.Title, w.X, w.Y, w.Width, w.Height, w.OnScreen)
	}
	if len(windows) == 0 || !desk.Caps().Capture {
		return
	}
	src, err := openWindowSource(windows[0], 60)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	start := time.Now()
	frames := 0
	for time.Since(start) < 2*time.Second {
		frame, err := src.Next(500 * time.Millisecond)
		if err != nil {
			continue
		}
		frames++
		if frames == 1 {
			t.Logf("first frame %dx%d after %v", frame.Width, frame.Height, time.Since(start))
		}
		_ = src.Release()
	}
	t.Logf("%d frames in 2s", frames)
}

func TestLiveLinuxWaylandWindowStream(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to encode a window")
	}
	windows, _ := platformWindows()
	if len(windows) == 0 {
		t.Skip("no windows")
	}
	backend, err := newPlatformBackend()
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	req := Request{Window: windows[0].ID, FPS: 60, Accept: "h264,hevc"}.Normalized()
	ctx := context.Background()
	start := time.Now()
	frames, bytes := 0, 0
	for time.Since(start) < 3*time.Second {
		f, err := backend.Capture(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Data) > 0 {
			if frames == 0 {
				t.Logf("first %s frame %dx%d key=%v after %v", f.Codec, f.Width, f.Height, f.Keyframe, time.Since(start))
			}
			frames++
			bytes += len(f.Data)
		}
	}
	t.Logf("%d encoded frames, %d KiB in 3s via %s", frames, bytes/1024, backend.Name())
}

// TestLiveLinuxWindowClick clicks the middle of a window through the session's
// input path and reports whether the window's picture changed.
func TestLiveLinuxWindowClick(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to click a real window")
	}
	want := os.Getenv("PORTRAIT_CLICK_APP")
	windows, _ := platformWindows()
	var target WindowInfo
	for _, w := range windows {
		if want == "" || strings.Contains(strings.ToLower(w.BundleID+w.App), strings.ToLower(want)) {
			target = w
			break
		}
	}
	if target.ID == "" {
		t.Skip("no window")
	}
	t.Logf("target %+v", target)
	src, err := openWindowSource(target, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	grab := func() []byte {
		var last []byte
		deadline := time.Now().Add(700 * time.Millisecond)
		for time.Now().Before(deadline) {
			f, err := src.Next(200 * time.Millisecond)
			if err != nil {
				continue
			}
			d := capture.DMABufOf(f.Surface)
			last = append(last[:0], unsafe.Slice((*byte)(d.CPU[0]), int(d.Pitches[0])*d.Height)...)
			_ = src.Release()
		}
		return last
	}
	backend, err := newPlatformBackend()
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	pb := backend.(*planckDesktopBackend)
	if li, ok := pb.input.inj.(interface{ Backend() string }); ok {
		t.Logf("injector=%s", li.Backend())
	}
	if out, err := os.ReadFile("/proc/bus/input/devices"); err == nil {
		for _, block := range strings.Split(string(out), "\n\n") {
			if strings.Contains(strings.ToLower(block), "planck") || strings.Contains(strings.ToLower(block), "portrait") {
				t.Logf("device:\n%s", block)
			}
		}
	}
	time.Sleep(1500 * time.Millisecond)
	for _, ev := range []string{"event21", "event22", "event23", "event24", "event25", "event26"} {
		if out, err := exec.Command("udevadm", "info", "-q", "property", "-n", "/dev/input/"+ev).Output(); err == nil && strings.Contains(string(out), "Planck") {
			var props []string
			for _, line := range strings.Split(string(out), "\n") {
				if strings.HasPrefix(line, "ID_INPUT") || strings.HasPrefix(line, "NAME") || strings.HasPrefix(line, "LIBINPUT") {
					props = append(props, line)
				}
			}
			t.Logf("%s: %s", ev, strings.Join(props, " "))
		}
	}
	pb.targetWindowInput(target)
	before := grab()
	ctx := context.Background()
	x, y := 0.5, 0.6
	if v := os.Getenv("PORTRAIT_CLICK_Y"); v != "" {
		fmt.Sscan(v, &y)
	}
	for _, ev := range []InputEvent{
		{Type: "move", X: x, Y: y},
		{Type: "down", Button: 1, Down: true},
		{Type: "up", Button: 1},
	} {
		if err := backend.SendInput(ctx, ev, 100, 100); err != nil {
			t.Fatalf("%s: %v", ev.Type, err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	after := grab()
	diff := 0
	for i := 0; i < len(before) && i < len(after); i += 4 {
		if before[i] != after[i] || before[i+1] != after[i+1] {
			diff++
		}
	}
	t.Logf("changed pixels: %d of %d", diff, len(before)/4)
}

func TestLiveLinuxVAAPIVBR(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to test VA-API VBR encoding")
	}
	raw, err := os.ReadFile("/tmp/test_desktop.bgra")
	if err != nil {
		t.Skip("missing /tmp/test_desktop.bgra")
	}
	devs := all.Devices()
	if len(devs) == 0 {
		t.Fatal("no VA-API devices")
	}
	srcW, srcH := 2256, 1504
	buf := capture.DMABuf{
		Fourcc:   capture.FourccXRGB8888,
		Modifier: capture.ModifierLinear,
		Width:    srcW,
		Height:   srcH,
		Planes:   1,
		Memory:   true,
		Serial:   1,
	}
	buf.Pitches[0] = uint32(srcW * 4)
	buf.CPU[0] = unsafe.Pointer(&raw[0])
	fr := capture.Frame{Surface: buf.Handle(), Format: capture.FormatBGRA8, Width: srcW, Height: srcH}

	for _, tc := range []struct {
		name       string
		outW, outH int
		kbps       int
		dump       string
	}{
		{"native-2256", 2256, 1504, 10000, "/tmp/portrait_vbr_native.h265"},
		{"scaled-1920", 1920, 1280, 10000, "/tmp/portrait_vbr_1920.h265"},
	} {
		enc, err := openVAAPIVBREncoder(devs[0].Adapter, encode.Config{
			Codec: encode.HEVC, Chroma: encode.NV12, Source: capture.FormatBGRA8,
			Width: tc.outW, Height: tc.outH, FPS: 60, BitrateKbps: tc.kbps,
		})
		if err != nil {
			t.Fatalf("%s open: %v", tc.name, err)
		}
		f, err := os.Create(tc.dump)
		if err != nil {
			enc.Close()
			t.Fatal(err)
		}
		var dst []byte
		var keyBytes, totalBytes int
		t0 := time.Now()
		for i := 0; i < 60; i++ {
			pkt, err := enc.Encode(fr, i == 0, dst)
			if err != nil {
				f.Close()
				enc.Close()
				t.Fatalf("%s frame %d: %v", tc.name, i, err)
			}
			if i == 0 {
				keyBytes = len(pkt.Data)
			}
			totalBytes += len(pkt.Data)
			_, _ = f.Write(pkt.Data)
		}
		elapsed := time.Since(t0)
		f.Close()
		enc.Close()
		t.Logf("%s (%dx%d): key=%d B, 60f total=%d KiB (%.2f Mbps), 60f encode=%v (%.1f fps)",
			tc.name, tc.outW, tc.outH, keyBytes, totalBytes/1024, float64(totalBytes)*8/1e6,
			elapsed.Round(time.Millisecond), 60.0/elapsed.Seconds())
	}
}
