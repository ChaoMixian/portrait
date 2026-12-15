//go:build darwin && !android && !ios

package screen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego/objc"
)

// Available reports whether this macOS host has a graphical desktop environment.
// Screen Recording permission is checked when a capture stream starts so app
// discovery and permission prompts remain reachable before TCC approval.
func Available() bool { return true }

type darwinBackend struct {
	hasOsascript bool
	mu           sync.Mutex
	started      bool
	displayID    string
	windowID     string
	windowInfo   WindowInfo
	windowDirty  bool
	windowStop   chan struct{}
	fps          int
	maxWidth     int
	bitrate      int
	codec        videoCodec
	src          *sckSource
	enc          videoEncoder
	forceKey     bool
	dst          []byte
	input        *inputSink
	// win carries input for a projected window to its app in the background.
	win *darwinWindowInput
}

func newPlatformBackend() (Backend, error) {
	if !sckAllowed() {
		return nil, ErrPermission
	}
	_, osaErr := exec.LookPath("osascript")
	b := &darwinBackend{hasOsascript: osaErr == nil, forceKey: true}
	b.input = newInputSink(func(ctx context.Context, text string) error {
		return b.injectText(ctx, text)
	})
	b.input.moveAbs = func(x, y float64, left, right, middle bool) error {
		postMouseMove(x, y, left, right, middle)
		return nil
	}
	b.win = newDarwinWindowInput()
	return b, nil
}

func (b *darwinBackend) Name() string {
	b.mu.Lock()
	c := b.codec
	b.mu.Unlock()
	return "screencapturekit-" + darwinCodecName(c)
}
func (b *darwinBackend) InputSupported() bool { return b.input.Supported() }

func darwinCodecName(c videoCodec) string {
	if c == videoHEVC {
		return "hevc"
	}
	return "h264"
}

func darwinCodecOrder(hint string) []videoCodec {
	seen := map[videoCodec]bool{}
	var out []videoCodec
	add := func(c videoCodec) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, part := range strings.Split(hint, ",") {
		switch normalizeCodec(part) {
		case "hevc":
			add(videoHEVC)
		case "h264":
			add(videoH264)
		}
	}
	if len(out) == 0 {
		add(videoHEVC)
		add(videoH264)
	}
	return out
}

func openDarwinVTEncoder(req Request, w, h int) (videoEncoder, videoCodec, error) {
	var lastErr error
	bitrate := requestBitrate(req)
	for _, codec := range darwinCodecOrder(requestCodecHint(req)) {
		enc, err := openVTEncoder(videoConfig{
			Codec: codec, Chroma: videoNV12, Source: screenFormatNV12,
			Width: w, Height: h, FPS: req.FPS, BitrateKbps: bitrate,
		})
		if err == nil {
			return WrapAnnexB(enc), codec, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errVideoUnavailable
	}
	return nil, 0, lastErr
}

func (b *darwinBackend) Capture(ctx context.Context, req Request) (EncodedFrame, error) {
	frame, ok, err := b.captureNative(req)
	if err != nil {
		return EncodedFrame{}, err
	}
	if !ok {
		return EncodedFrame{}, errVideoUnavailable
	}
	return frame, nil
}

func (b *darwinBackend) captureNative(req Request) (EncodedFrame, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.started {
		b.started = true
		if req.Window != "" {
			if err := b.startWindowLocked(req); err != nil {
				b.started = false
				return EncodedFrame{}, false, err
			}
		} else {
			if err := b.startDisplayLocked(req); err != nil {
				b.started = false
				return EncodedFrame{}, false, err
			}
		}
	}
	if b.enc != nil && b.bitrate != requestBitrate(req) {
		if err := b.enc.SetBitrate(requestBitrate(req)); err == nil {
			b.bitrate = requestBitrate(req)
		}
	}
	targetChanged := b.windowID != req.Window || (req.Window == "" && req.Display != "" && b.displayID != req.Display)
	if targetChanged || b.windowDirty || b.fps != req.FPS || b.maxWidth != req.MaxWidth {
		b.windowDirty = false
		b.closeNativeLocked()
		b.started = false
		return EncodedFrame{Codec: darwinCodecName(b.codec)}, true, nil
	}
	if b.enc == nil || b.src == nil {
		return EncodedFrame{}, false, errVideoUnavailable
	}
	frame, err := b.src.Next(250 * time.Millisecond)
	if err != nil {
		if err == errScreenTimeout {
			return EncodedFrame{Codec: darwinCodecName(b.codec)}, true, nil
		}
		b.closeNativeLocked()
		return EncodedFrame{}, false, nil
	}
	key := b.forceKey
	b.forceKey = false
	pkt, err := b.enc.Encode(frame, key, b.dst)
	w, h := frame.Width, frame.Height
	_ = b.src.Release()
	if err != nil {
		if err == errVideoDropped {
			return EncodedFrame{Codec: darwinCodecName(b.codec)}, true, nil
		}
		b.closeNativeLocked()
		return EncodedFrame{}, false, nil
	}
	owned := append([]byte(nil), pkt.Data...)
	if cap(b.dst) < cap(pkt.Data) {
		b.dst = make([]byte, 0, cap(pkt.Data))
	} else {
		b.dst = pkt.Data[:0]
	}
	return EncodedFrame{Codec: darwinCodecName(b.codec), Data: owned, Keyframe: pkt.Keyframe, Width: w, Height: h, PTS: pkt.PTS}, true, nil
}

func (b *darwinBackend) startDisplayLocked(req Request) error {
	displays, err := sckDisplays()
	if err != nil {
		return err
	}
	var display screenDisplay
	for _, d := range displays {
		if d.ID == req.Display || req.Display == "" && d.Primary || display.ID == "" {
			display = d
		}
	}
	b.displayID, b.windowID, b.windowInfo = display.ID, "", WindowInfo{}
	b.fps, b.maxWidth = req.FPS, req.MaxWidth
	b.input.SetTarget(DisplayInfo{
		ID: display.ID, Name: display.Name, X: display.X, Y: display.Y,
		Width: display.Width, Height: display.Height, Primary: display.Primary,
	}, 0, 0, 0, 0)
	id, _ := strconv.ParseUint(display.ID, 10, 32)
	w, h := display.Width, display.Height
	if req.MaxWidth > 0 && w > req.MaxWidth {
		w = req.MaxWidth
		h = display.Height * w / display.Width
	}
	w &^= 1
	h &^= 1
	src, err := openSCKDisplay(uint32(id), w, h, req.FPS, Pixel420v)
	if err != nil {
		return err
	}
	enc, codec, err := openDarwinVTEncoder(req, w, h)
	if err != nil {
		_ = src.Close()
		return err
	}
	b.src, b.enc, b.codec = src, enc, codec
	b.bitrate = requestBitrate(req)
	b.dst = make([]byte, 0, 4<<20)
	b.forceKey = true
	return nil
}

func (b *darwinBackend) startWindowLocked(req Request) error {
	wid, err := strconv.ParseUint(req.Window, 10, 32)
	if err != nil {
		return fmt.Errorf("screen: invalid window id %q", req.Window)
	}
	src, win, err := openSCKWindow(uint32(wid), req.MaxWidth, req.FPS, Pixel420v)
	if err != nil {
		return err
	}
	enc, codec, err := openDarwinVTEncoder(req, src.width, src.height)
	if err != nil {
		_ = src.Close()
		return err
	}
	b.displayID = ""
	b.windowID = win.ID
	b.windowInfo = win
	b.windowDirty = false
	b.fps, b.maxWidth = req.FPS, req.MaxWidth
	b.win.SetWindow(win)
	b.src, b.enc, b.codec = src, enc, codec
	b.bitrate = requestBitrate(req)
	b.dst = make([]byte, 0, 4<<20)
	b.forceKey = true
	b.startWindowWatcherLocked(win.ID)
	return nil
}

func (b *darwinBackend) startWindowWatcherLocked(windowID string) {
	b.stopWindowWatcherLocked()
	stop := make(chan struct{})
	b.windowStop = stop
	go func() {
		ticker := time.NewTicker(900 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				wins, err := sckWindows()
				if err != nil {
					continue
				}
				b.mu.Lock()
				if b.windowID != windowID || b.windowStop != stop {
					b.mu.Unlock()
					return
				}
				found := false
				for _, w := range wins {
					if w.ID == windowID {
						found = true
						if w.Width != b.windowInfo.Width || w.Height != b.windowInfo.Height {
							b.windowDirty = true
						}
						if w != b.windowInfo {
							b.windowInfo = w
							b.win.SetWindow(w)
						}
						break
					}
				}
				if !found {
					// Stop sending to a vanished window. Never fall back to
					// the application's remaining window or the foreground.
					b.win.SetWindow(WindowInfo{})
					b.windowDirty = true
				}
				b.mu.Unlock()
			}
		}
	}()
}

func (b *darwinBackend) stopWindowWatcherLocked() {
	if b.windowStop != nil {
		close(b.windowStop)
		b.windowStop = nil
	}
}

func requestBitrate(req Request) int {
	if req.Bitrate > 0 {
		return req.Bitrate
	}
	return bitrateFor(req.FPS)
}

func (b *darwinBackend) RequestKeyframe() {
	b.mu.Lock()
	b.forceKey = true
	b.mu.Unlock()
}

func (b *darwinBackend) DisplayID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.displayID
}

func (b *darwinBackend) WindowState() (string, string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowID, b.windowInfo.Title, b.windowInfo.App
}

func platformDisplays() ([]DisplayInfo, error) {
	displays, err := sckDisplays()
	if err != nil {
		return nil, err
	}
	out := make([]DisplayInfo, 0, len(displays))
	for _, d := range displays {
		out = append(out, DisplayInfo{
			ID: d.ID, Name: d.Name, Width: d.Width, Height: d.Height,
			Refresh: d.Refresh, Primary: d.Primary,
		})
	}
	return out, nil
}

func platformWindows() ([]WindowInfo, error) {
	return sckWindows()
}

func platformApps() ([]AppInfo, error) {
	home, _ := os.UserHomeDir()
	dirs := []string{"/Applications", "/System/Applications"}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	seen := make(map[string]bool)
	var apps []AppInfo
	addApp := func(full, name string) {
		title := strings.TrimSuffix(name, ".app")
		key := strings.ToLower(title)
		if title == "" || seen[key] {
			return
		}
		seen[key] = true
		apps = append(apps, AppInfo{
			ID:   full,
			Name: title,
			Path: full,
		})
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			full := filepath.Join(dir, name)
			if strings.HasSuffix(name, ".app") {
				addApp(full, name)
				continue
			}
			// Scan one level of subfolders (e.g. Utilities, Chrome Apps.localized).
			if e.IsDir() && !strings.HasPrefix(name, ".") {
				subEntries, subErr := os.ReadDir(full)
				if subErr != nil {
					continue
				}
				for _, sub := range subEntries {
					if strings.HasSuffix(sub.Name(), ".app") {
						addApp(filepath.Join(full, sub.Name()), sub.Name())
					}
				}
			}
		}
	}
	sort.Slice(apps, func(i, j int) bool {
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps, nil
}

func launchPlatformApp(ctx context.Context, appID, appPath string) (string, error) {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = strings.TrimSpace(appID)
	}
	if target == "" {
		return "", errors.New("screen: app path or id is required")
	}
	if err := exec.CommandContext(ctx, "open", "-g", "-a", target).Run(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(filepath.Base(target), ".app"), nil
}

func platformAppHints(appID, appPath string) (bundleID string, hints []string) {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = strings.TrimSpace(appID)
	}
	if target == "" {
		return "", nil
	}
	base := strings.TrimSuffix(filepath.Base(target), ".app")
	if base != "" {
		hints = append(hints, base)
	}
	withAutoreleasePool(func() {
		bundleCls := objc.GetClass("NSBundle")
		if bundleCls != 0 {
			bundle := objc.ID(bundleCls).Send(sel("bundleWithPath:"), nsString(target))
			if bundle != 0 {
				bundleID = goString(bundle.Send(sel("bundleIdentifier")))
				for _, key := range []string{"CFBundleDisplayName", "CFBundleName"} {
					val := bundle.Send(sel("objectForInfoDictionaryKey:"), nsString(key))
					if name := goString(val); name != "" {
						hints = append(hints, name)
					}
				}
			}
		}
	})
	return bundleID, hints
}

func (b *darwinBackend) closeNativeLocked() {
	b.stopWindowWatcherLocked()
	if b.win != nil {
		b.win.SetWindow(WindowInfo{})
	}
	if b.enc != nil {
		_ = b.enc.Close()
		b.enc = nil
	}
	if b.src != nil {
		_ = b.src.Close()
		b.src = nil
	}
}

func bitrateFor(fps int) int {
	if fps >= 60 {
		return 16000
	}
	if fps >= 30 {
		return 8000
	}
	return 4000
}

func (b *darwinBackend) Close() error {
	b.mu.Lock()
	b.closeNativeLocked()
	if b.win != nil {
		b.win.Close()
	}
	b.mu.Unlock()
	if err := b.input.Close(); err != nil {
		return err
	}
	return nil
}

func (b *darwinBackend) SendInput(ctx context.Context, ev InputEvent, width, height int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.windowID != "" && b.win.Send(ev) {
		return nil
	}
	return b.input.Send(ctx, ev, width, height)
}

func (b *darwinBackend) injectText(ctx context.Context, text string) error {
	if !b.hasOsascript || text == "" {
		return nil
	}
	escaped := strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`)
	return exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)).Run()
}
