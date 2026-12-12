//go:build linux

package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type linuxDisplayEnv struct {
	waylandDisplay string
	xdgRuntimeDir  string
	x11Display     string
	xAuthority     string
}

func detectLinuxDisplay() linuxDisplayEnv {
	env := linuxDisplayEnv{
		waylandDisplay: strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")),
		xdgRuntimeDir:  strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")),
		x11Display:     strings.TrimSpace(os.Getenv("DISPLAY")),
		xAuthority:     strings.TrimSpace(os.Getenv("XAUTHORITY")),
	}
	if env.xdgRuntimeDir == "" {
		candidate := fmt.Sprintf("/run/user/%d", os.Getuid())
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			env.xdgRuntimeDir = candidate
		}
	}
	if env.waylandDisplay == "" && env.xdgRuntimeDir != "" {
		if matches, err := filepath.Glob(filepath.Join(env.xdgRuntimeDir, "wayland-*")); err == nil {
			for _, m := range matches {
				base := filepath.Base(m)
				if !strings.HasSuffix(base, ".lock") {
					env.waylandDisplay = base
					break
				}
			}
		}
	}
	if env.x11Display == "" {
		if matches, err := filepath.Glob("/tmp/.X11-unix/X*"); err == nil && len(matches) > 0 {
			var nums []int
			for _, m := range matches {
				raw := strings.TrimPrefix(filepath.Base(m), "X")
				if n, convErr := strconv.Atoi(raw); convErr == nil {
					nums = append(nums, n)
				}
			}
			sort.Ints(nums)
			if len(nums) > 0 {
				env.x11Display = ":" + strconv.Itoa(nums[0])
			}
		}
	}
	if env.xAuthority == "" {
		if home, err := os.UserHomeDir(); err == nil {
			candidate := filepath.Join(home, ".Xauthority")
			if _, err := os.Stat(candidate); err == nil {
				env.xAuthority = candidate
			}
		}
	}
	return env
}

func (e linuxDisplayEnv) cmdEnv() []string {
	out := append([]string(nil), os.Environ()...)
	if e.xdgRuntimeDir != "" {
		out = append(out, "XDG_RUNTIME_DIR="+e.xdgRuntimeDir)
	}
	if e.waylandDisplay != "" {
		out = append(out, "WAYLAND_DISPLAY="+e.waylandDisplay)
	}
	if e.x11Display != "" {
		out = append(out, "DISPLAY="+e.x11Display)
	}
	if e.xAuthority != "" {
		out = append(out, "XAUTHORITY="+e.xAuthority)
	}
	return out
}

// Available reports whether this Linux host has an active graphical display
// and a supported capture tool (grim on Wayland, or ffmpeg/scrot on X11).
func Available() bool {
	_, err := newPlatformBackend()
	return err == nil
}

type linuxBackend struct {
	mu      sync.Mutex
	modes   []string // ordered capture candidates; working mode is promoted to index 0
	env     linuxDisplayEnv
	xdotool string
}

func newPlatformBackend() (Backend, error) {
	env := detectLinuxDisplay()
	xdotoolPath, _ := exec.LookPath("xdotool")
	var modes []string
	if env.waylandDisplay != "" {
		if _, err := exec.LookPath("grim"); err == nil {
			modes = append(modes, "grim")
		}
	}
	if env.x11Display != "" {
		if _, err := exec.LookPath("ffmpeg"); err == nil {
			modes = append(modes, "ffmpeg")
		}
		if _, err := exec.LookPath("scrot"); err == nil {
			modes = append(modes, "scrot")
		}
		if _, err := exec.LookPath("import"); err == nil {
			modes = append(modes, "import")
		}
	}
	if len(modes) == 0 {
		return nil, errors.New("screen: no graphical display or capture tool (grim/ffmpeg/scrot/import) detected")
	}
	return &linuxBackend{modes: modes, env: env, xdotool: xdotoolPath}, nil
}

func (b *linuxBackend) Name() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.modes) == 0 {
		return "linux"
	}
	return b.modes[0]
}

func (b *linuxBackend) InputSupported() bool { return b.xdotool != "" && b.env.x11Display != "" }

func (b *linuxBackend) Capture(ctx context.Context, req Request) ([]byte, int, int, error) {
	b.mu.Lock()
	candidates := append([]string(nil), b.modes...)
	b.mu.Unlock()

	var lastErr error
	for idx, mode := range candidates {
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(candidates) > 1 && idx < len(candidates)-1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
		}
		jpegBytes, w, h, err := b.captureWith(attemptCtx, mode, req)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			if idx > 0 {
				b.promoteMode(mode)
			}
			return jpegBytes, w, h, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("screen: no capture backend available")
	}
	return nil, 0, 0, lastErr
}

func (b *linuxBackend) promoteMode(mode string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	reordered := make([]string, 0, len(b.modes))
	reordered = append(reordered, mode)
	for _, item := range b.modes {
		if item != mode {
			reordered = append(reordered, item)
		}
	}
	b.modes = reordered
}

func (b *linuxBackend) captureWith(ctx context.Context, mode string, req Request) ([]byte, int, int, error) {
	var raw []byte
	var err error
	switch mode {
	case "grim":
		cmd := exec.CommandContext(ctx, "grim", "-t", "jpeg", "-q", strconv.Itoa(req.Quality), "-")
		cmd.Env = b.env.cmdEnv()
		raw, err = cmd.Output()
	case "ffmpeg":
		cmd := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "x11grab", "-i", b.env.x11Display, "-frames:v", "1", "-f", "image2pipe", "-vcodec", "mjpeg", "-")
		cmd.Env = b.env.cmdEnv()
		raw, err = cmd.Output()
	case "scrot":
		tmp, tErr := os.CreateTemp("", "portrait-screen-*.jpg")
		if tErr != nil {
			return nil, 0, 0, tErr
		}
		path := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(path)
		cmd := exec.CommandContext(ctx, "scrot", "-o", path)
		cmd.Env = b.env.cmdEnv()
		if err = cmd.Run(); err == nil {
			raw, err = os.ReadFile(path)
		}
	case "import":
		cmd := exec.CommandContext(ctx, "import", "-window", "root", "-silent", "jpeg:-")
		cmd.Env = b.env.cmdEnv()
		raw, err = cmd.Output()
	default:
		return nil, 0, 0, errors.New("screen: unsupported capture backend")
	}
	if err != nil {
		return nil, 0, 0, fmtErr("%w (%s): %v", ErrCapture, mode, err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeImageJPEG(img, req.MaxWidth, req.Quality)
}

func (b *linuxBackend) SendInput(ctx context.Context, ev InputEvent, width, height int) error {
	if !b.InputSupported() {
		return nil
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, b.xdotool, args...)
		cmd.Env = b.env.cmdEnv()
		return cmd.Run()
	}
	x := strconv.Itoa(clampCoord(ev.X, width))
	y := strconv.Itoa(clampCoord(ev.Y, height))
	switch ev.Type {
	case "move":
		return run("mousemove", "--sync", x, y)
	case "click":
		btn := "1"
		if ev.Button == 2 {
			btn = "2"
		} else if ev.Button == 3 {
			btn = "3"
		}
		if ev.Double {
			return run("mousemove", "--sync", x, y, "click", "--repeat", "2", btn)
		}
		return run("mousemove", "--sync", x, y, "click", btn)
	case "wheel":
		btn := "5"
		if ev.DY > 0 {
			btn = "4"
		}
		return run("mousemove", "--sync", x, y, "click", btn)
	case "text":
		if ev.Text == "" {
			return nil
		}
		return run("type", "--clearmodifiers", "--delay", "0", ev.Text)
	case "key":
		keyName := mapX11Key(ev.Key)
		if keyName == "" {
			return nil
		}
		var parts []string
		if ev.Ctrl {
			parts = append(parts, "ctrl")
		}
		if ev.Alt {
			parts = append(parts, "alt")
		}
		if ev.Shift {
			parts = append(parts, "shift")
		}
		if ev.Meta {
			parts = append(parts, "super")
		}
		parts = append(parts, keyName)
		return run("key", strings.Join(parts, "+"))
	}
	return nil
}

func mapX11Key(key string) string {
	switch key {
	case "Enter":
		return "Return"
	case "Backspace":
		return "BackSpace"
	case "Escape":
		return "Escape"
	case "Tab":
		return "Tab"
	case " ":
		return "space"
	case "Delete":
		return "Delete"
	case "ArrowUp":
		return "Up"
	case "ArrowDown":
		return "Down"
	case "ArrowLeft":
		return "Left"
	case "ArrowRight":
		return "Right"
	case "Home":
		return "Home"
	case "End":
		return "End"
	case "PageUp":
		return "Prior"
	case "PageDown":
		return "Next"
	default:
		if len(key) == 1 {
			return key
		}
		return ""
	}
}
