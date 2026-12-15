//go:build (windows || (linux && !android && (amd64 || arm64))) && !android && !ios

package screen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode"
)

type windowCropper interface {
	Crop(frame capture.Frame, x, y, w, h int) (capture.Frame, bool)
	Close()
}

type frameScaler interface {
	Scale(frame capture.Frame, dstW, dstH int) (capture.Frame, bool)
	Close()
}

// planckVideo uses Planck's per-platform display capture and hardware
// encoders. It is deliberately small: the WebUI needs Annex-B H.264/HEVC,
// so frames are passed through unchanged while parameter sets stay attached
// to every keyframe by the backends.
type planckVideo struct {
	mu sync.Mutex

	src       *display.Source
	displayID string
	windowID  string
	winInfo   WindowInfo
	cropper   windowCropper
	scaler    frameScaler
	winStop   chan struct{}
	onWinMove func(WindowInfo)
	fps       int
	encFPS    int
	bitrate   int
	maxWidth  int

	enc    encode.Encoder
	codec  encode.Codec
	srcFmt capture.Format
	w, h   int
	inW    int
	inH    int

	forceKey    bool
	lastFrameAt time.Time
	dst         []byte
	pts         int64
}

func openPlanckVideo(req Request, codecHint string) (*planckVideo, error) {
	var winInfo WindowInfo
	if req.Window != "" {
		if found, ok := lookupPlatformWindow(req.Window); ok {
			winInfo = found
		} else {
			return nil, fmt.Errorf("screen: window %q not found", req.Window)
		}
		src, err := openWindowSource(winInfo, req.FPS)
		if err != nil {
			return nil, err
		}
		if src != nil {
			v := &planckVideo{
				src: src, displayID: src.Display.ID,
				windowID: req.Window, winInfo: winInfo,
				fps: req.FPS, bitrate: bitrateForRequest(req), maxWidth: req.MaxWidth, forceKey: true,
			}
			v.startWindowWatcherLocked(req.Window)
			return v, nil
		}
	}
	displays, err := display.List()
	if err != nil {
		return nil, err
	}
	if len(displays) == 0 {
		return nil, errors.New("screen: no capturable display")
	}
	want := req.Display
	var picked capture.Display
	if req.Window != "" {
		cx := winInfo.X + winInfo.Width/2
		cy := winInfo.Y + winInfo.Height/2
		for _, d := range displays {
			if cx >= d.X && cx < d.X+d.Width && cy >= d.Y && cy < d.Y+d.Height {
				picked = d
				break
			}
		}
	}
	if picked.ID == "" {
		for _, d := range displays {
			if d.ID == want || want == "" && d.Primary {
				picked = d
			}
		}
	}
	if picked.ID == "" && len(displays) > 0 {
		picked = displays[0]
	}
	src, err := display.Open(picked.ID, display.Options{FPS: req.FPS})
	if err != nil {
		return nil, err
	}
	v := &planckVideo{
		src: src, displayID: src.Display.ID,
		windowID: req.Window, winInfo: winInfo,
		scaler: newFrameScaler(src),
		fps:    req.FPS, bitrate: bitrateForRequest(req), maxWidth: req.MaxWidth, forceKey: true,
	}
	if req.Window != "" {
		v.cropper = newWindowCropper(src)
		v.startWindowWatcherLocked(req.Window)
	}
	return v, nil
}

func lookupPlatformWindow(id string) (WindowInfo, bool) {
	wins, err := platformWindows()
	if err != nil {
		return WindowInfo{}, false
	}
	for _, w := range wins {
		if w.ID == id {
			return w, true
		}
	}
	return WindowInfo{}, false
}

func (v *planckVideo) startWindowWatcherLocked(windowID string) {
	v.stopWindowWatcherLocked()
	stop := make(chan struct{})
	v.winStop = stop
	go func() {
		ticker := time.NewTicker(800 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				found, ok := lookupPlatformWindow(windowID)
				if !ok {
					continue
				}
				v.mu.Lock()
				if v.windowID != windowID {
					v.mu.Unlock()
					return
				}
				changed := found.X != v.winInfo.X || found.Y != v.winInfo.Y ||
					found.Width != v.winInfo.Width || found.Height != v.winInfo.Height ||
					found.Title != v.winInfo.Title
				v.winInfo = found
				cb := v.onWinMove
				v.mu.Unlock()
				if changed && cb != nil {
					cb(found)
				}
			}
		}
	}()
}

func (v *planckVideo) stopWindowWatcherLocked() {
	if v.winStop != nil {
		close(v.winStop)
		v.winStop = nil
	}
}

func (v *planckVideo) windowCropRect(frameW, frameH int) (x, y, w, h int, ok bool) {
	if v.windowID == "" || v.cropper == nil || v.src == nil {
		return 0, 0, 0, 0, false
	}
	rx := v.winInfo.X - v.src.Display.X
	ry := v.winInfo.Y - v.src.Display.Y
	rw := v.winInfo.Width
	rh := v.winInfo.Height
	if rx < 0 {
		rw += rx
		rx = 0
	}
	if ry < 0 {
		rh += ry
		ry = 0
	}
	if rx+rw > frameW {
		rw = frameW - rx
	}
	if ry+rh > frameH {
		rh = frameH - ry
	}
	rx &^= 1
	ry &^= 1
	rw &^= 1
	rh &^= 1
	if rw < 64 || rh < 64 || rx >= frameW || ry >= frameH {
		return 0, 0, 0, 0, false
	}
	return rx, ry, rw, rh, true
}

func targetEncodeSize(srcW, srcH, maxWidth int, canScale bool) (int, int) {
	w, h := srcW&^1, srcH&^1
	if canScale && maxWidth > 0 && w > maxWidth {
		h = (srcH * maxWidth / srcW) &^ 1
		w = maxWidth &^ 1
	}
	return w, h
}

func (v *planckVideo) openEncoder(frame capture.Frame, req Request) error {
	if v.enc != nil {
		_ = v.enc.Close()
		v.enc = nil
	}
	if frame.Width < 2 || frame.Height < 2 {
		return errors.New("screen: display is too small to encode")
	}
	devices := planckEncodeDevices(v.src)
	codecHint := requestCodecHint(req)
	var lastErr error
	trySoftware := func() bool {
		cfg := encode.Config{
			Codec: encode.H264, Chroma: encode.NV12, Source: frame.Format,
			Width: frame.Width, Height: frame.Height, FPS: v.fps, BitrateKbps: v.bitrate,
		}
		enc, err := planckSoftwareEncoder(cfg, v.src)
		if err != nil {
			lastErr = err
			return false
		}
		v.enc, v.codec, v.srcFmt = enc, encode.H264, frame.Format
		v.w, v.h = frame.Width, frame.Height
		v.inW, v.inH, v.maxWidth, v.encFPS = frame.Width, frame.Height, req.MaxWidth, v.fps
		v.dst = make([]byte, 0, 2<<20)
		return true
	}
	if len(devices) == 0 {
		if trySoftware() {
			return nil
		}
		return fmt.Errorf("%w: %v", errVideoUnavailable, lastErr)
	}
	for _, codec := range planckCodecs(codecHint) {
		for _, dev := range devices {
			w, h := targetEncodeSize(frame.Width, frame.Height, req.MaxWidth, planckSupportsScaling(dev))
			if w < 2 || h < 2 {
				continue
			}
			cfg := encode.Config{
				Codec: codec, Chroma: encode.NV12, Source: frame.Format,
				Width: w, Height: h, FPS: v.fps, BitrateKbps: v.bitrate,
			}
			enc, err := planckOpenEncoder(cfg, dev)
			if err == nil {
				v.enc, v.codec, v.srcFmt, v.w, v.h = enc, codec, frame.Format, w, h
				v.inW, v.inH, v.maxWidth, v.encFPS = frame.Width, frame.Height, req.MaxWidth, v.fps
				v.dst = make([]byte, 0, 2<<20)
				return nil
			}
			lastErr = err
		}
	}
	if trySoftware() {
		return nil
	}
	if lastErr == nil {
		lastErr = errVideoUnavailable
	}
	return fmt.Errorf("%w: %v", errVideoUnavailable, lastErr)
}

func planckCodecs(hint string) []encode.Codec {
	seen := map[encode.Codec]bool{}
	var out []encode.Codec
	add := func(c encode.Codec) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	switch normalizeCodec(hint) {
	case "av1":
		add(encode.AV1)
	case "hevc":
		add(encode.HEVC)
	case "h264":
		add(encode.H264)
	}
	if len(out) == 0 {
		for _, c := range strings.Split(hint, ",") {
			switch normalizeCodec(c) {
			case "av1":
				add(encode.AV1)
			case "hevc":
				add(encode.HEVC)
			case "h264":
				add(encode.H264)
			}
		}
	}
	if len(out) == 0 {
		add(encode.HEVC)
		add(encode.AV1)
	}
	add(encode.H264)
	return out
}

func (v *planckVideo) DisplayID() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.displayID
}

func (v *planckVideo) Codec() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return planckCodecName(v.codec)
}

func planckCodecName(c encode.Codec) string {
	switch c {
	case encode.H264:
		return "h264"
	case encode.HEVC:
		return "hevc"
	case encode.AV1:
		return "av1"
	}
	return ""
}

func (v *planckVideo) RequestKeyframe() {
	v.mu.Lock()
	v.forceKey = true
	v.mu.Unlock()
}

func (v *planckVideo) Capture(ctx context.Context, req Request) (EncodedFrame, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	targetChanged := v.windowID != req.Window || (req.Window == "" && req.Display != "" && v.displayID != req.Display)
	if v.src == nil || targetChanged {
		return EncodedFrame{}, v.reopen(req)
	}
	if req.FPS > 0 && req.FPS != v.fps {
		v.fps = req.FPS
	}
	if req.Bitrate > 0 && req.Bitrate != v.bitrate && v.enc != nil {
		if err := v.enc.SetBitrate(req.Bitrate); err == nil {
			v.bitrate = req.Bitrate
		}
	}
	// Pace high-refresh monitors (e.g. 144Hz/240Hz DXGI) before acquiring the
	// next frame so the compositor folds intermediate presents into the newest image.
	if v.fps > 0 && !v.forceKey && !v.lastFrameAt.IsZero() {
		minGap := (time.Second / time.Duration(v.fps)) * 9 / 10
		if wait := minGap - time.Since(v.lastFrameAt); wait > time.Millisecond {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return EncodedFrame{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
	frame, err := v.src.Next(250 * time.Millisecond)
	if errors.Is(err, capture.ErrTimeout) {
		return EncodedFrame{Codec: planckCodecName(v.codec)}, nil
	}
	if errors.Is(err, capture.ErrAccessLost) {
		_ = v.closeSource()
		if err := v.reopen(req); err != nil {
			return EncodedFrame{}, err
		}
		return EncodedFrame{}, nil
	}
	if err != nil {
		return EncodedFrame{}, err
	}
	defer v.src.Release()

	if cx, cy, cw, ch, ok := v.windowCropRect(frame.Width, frame.Height); ok {
		if cropped, croppedOK := v.cropper.Crop(frame, cx, cy, cw, ch); croppedOK {
			frame = cropped
		}
	}
	if v.scaler != nil && req.MaxWidth > 0 && frame.Width > req.MaxWidth {
		wantW, wantH := targetEncodeSize(frame.Width, frame.Height, req.MaxWidth, true)
		if scaled, ok := v.scaler.Scale(frame, wantW, wantH); ok {
			frame = scaled
		}
	}

	if v.enc == nil || frame.Format != v.srcFmt || frame.Width != v.inW || frame.Height != v.inH || req.MaxWidth != v.maxWidth || v.fps != v.encFPS {
		if err := v.openEncoder(frame, req); err != nil {
			return EncodedFrame{}, err
		}
		v.forceKey = true
	}
	key := v.forceKey
	v.forceKey = false
	pkt, err := v.enc.Encode(frame, key, v.dst)
	if err != nil {
		if errors.Is(err, encode.ErrDropped) {
			return EncodedFrame{Codec: planckCodecName(v.codec)}, nil
		}
		return EncodedFrame{}, err
	}
	if len(pkt.Data) == 0 {
		return EncodedFrame{Codec: planckCodecName(v.codec)}, nil
	}
	owned := append([]byte(nil), pkt.Data...)
	v.recycle(pkt.Data)
	v.lastFrameAt = time.Now()
	v.pts = pkt.PTS
	return EncodedFrame{
		Codec: planckCodecName(v.codec), Data: owned, Keyframe: pkt.Keyframe,
		Width: v.w, Height: v.h, PTS: v.pts,
	}, nil
}

func (v *planckVideo) recycle(data []byte) {
	if cap(v.dst) < cap(data) {
		v.dst = make([]byte, 0, cap(data))
	} else {
		v.dst = data[:0]
	}
}

func (v *planckVideo) reopen(req Request) error {
	v.stopWindowWatcherLocked()
	if v.cropper != nil {
		v.cropper.Close()
		v.cropper = nil
	}
	if v.scaler != nil {
		v.scaler.Close()
		v.scaler = nil
	}
	if v.enc != nil {
		_ = v.enc.Close()
		v.enc = nil
	}
	if err := v.closeSource(); err != nil {
		return err
	}
	req = req.Normalized()
	cb := v.onWinMove
	next, err := openPlanckVideo(req, requestCodecHint(req))
	if err != nil {
		return err
	}
	v.src = next.src
	v.displayID = next.displayID
	v.windowID = next.windowID
	v.winInfo = next.winInfo
	v.cropper = next.cropper
	v.scaler = next.scaler
	v.winStop = next.winStop
	v.onWinMove = cb
	next.onWinMove = cb
	v.fps = next.fps
	v.encFPS = next.encFPS
	v.bitrate = next.bitrate
	v.maxWidth = next.maxWidth
	v.enc = next.enc
	v.codec = next.codec
	v.srcFmt = next.srcFmt
	v.w, v.h, v.inW, v.inH = next.w, next.h, next.inW, next.inH
	v.lastFrameAt = time.Time{}
	v.dst = next.dst
	v.forceKey = true
	return nil
}

func (v *planckVideo) closeSource() error {
	if v.src == nil {
		return nil
	}
	err := v.src.Close()
	v.src = nil
	return err
}

func (v *planckVideo) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stopWindowWatcherLocked()
	if v.cropper != nil {
		v.cropper.Close()
		v.cropper = nil
	}
	if v.scaler != nil {
		v.scaler.Close()
		v.scaler = nil
	}
	var err error
	if v.enc != nil {
		err = v.enc.Close()
		v.enc = nil
	}
	if serr := v.closeSource(); err == nil {
		err = serr
	}
	return err
}

func planckDisplays() ([]DisplayInfo, error) {
	displays, err := display.List()
	if err != nil {
		return nil, err
	}
	return planckDisplayInfos(displays), nil
}

func planckDisplayInfos(displays []capture.Display) []DisplayInfo {
	out := make([]DisplayInfo, 0, len(displays))
	for _, d := range displays {
		out = append(out, DisplayInfo{
			ID: d.ID, Name: d.Name, X: d.X, Y: d.Y, Width: d.Width, Height: d.Height,
			Refresh: d.Refresh, Primary: d.Primary,
		})
	}
	return out
}

func planckDeviceForID(displays []DisplayInfo, id string) DisplayInfo {
	for _, d := range displays {
		if d.ID == id || id == "" && d.Primary {
			return d
		}
	}
	if len(displays) > 0 {
		return displays[0]
	}
	return DisplayInfo{}
}

func planckDesktopBounds(displays []DisplayInfo) (minX, minY, maxX, maxY int) {
	for i, d := range displays {
		if i == 0 || d.X < minX {
			minX = d.X
		}
		if i == 0 || d.Y < minY {
			minY = d.Y
		}
		if i == 0 || d.X+d.Width > maxX {
			maxX = d.X + d.Width
		}
		if i == 0 || d.Y+d.Height > maxY {
			maxY = d.Y + d.Height
		}
	}
	return
}

func bitrateForRequest(req Request) int {
	if req.Bitrate > 0 {
		return req.Bitrate
	}
	if req.MaxWidth >= 2400 || req.FPS >= 60 {
		return 16000
	}
	if req.FPS >= 30 {
		return 8000
	}
	return 4000
}

// planckDesktopBackend shares video lifecycle, failure backoff, and display
// target synchronization between the Windows and Linux backends.
type planckDesktopBackend struct {
	platform string

	mu       sync.Mutex
	video    *planckVideo
	videoErr error
	tried    time.Time
	input    *inputSink
	inputDID string
	inputWID string
	// window is the projected window input goes to; zero for a display.
	window WindowInfo
	// blocked is set when the desktop refused to focus the window (locked).
	blocked bool
}

// InputBlocked reports that the last input could not reach the window.
func (b *planckDesktopBackend) InputBlocked() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.blocked
}

func newPlanckDesktopBackend(platform string, textFn func(context.Context, string) error) *planckDesktopBackend {
	b := &planckDesktopBackend{
		platform: platform,
		input:    newInputSink(textFn),
	}
	b.input.onActivate = func() {
		b.mu.Lock()
		win := b.window
		b.mu.Unlock()
		if win.ID == "" {
			return
		}
		focused := activatePlatformWindow(win)
		b.mu.Lock()
		b.blocked = !focused
		b.mu.Unlock()
	}
	return b
}

func (b *planckDesktopBackend) Name() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.video != nil {
		if codec := b.video.Codec(); codec != "" {
			return "planck-" + codec
		}
	}
	return b.platform
}

func (b *planckDesktopBackend) InputSupported() bool { return b.input.Supported() }

func (b *planckDesktopBackend) Capture(ctx context.Context, req Request) (EncodedFrame, error) {
	b.mu.Lock()
	video := b.video
	recentFailure := time.Since(b.tried) < 30*time.Second
	b.mu.Unlock()

	if video == nil {
		if recentFailure {
			b.mu.Lock()
			videoErr := b.videoErr
			b.mu.Unlock()
			if videoErr != nil {
				return EncodedFrame{}, videoErr
			}
			return EncodedFrame{}, errVideoUnavailable
		}
		next, err := openPlanckVideo(req, requestCodecHint(req))
		if err != nil {
			b.mu.Lock()
			b.videoErr, b.tried = err, time.Now()
			b.mu.Unlock()
			return EncodedFrame{}, err
		}
		next.mu.Lock()
		next.onWinMove = func(win WindowInfo) {
			b.targetWindowInput(win)
		}
		winInfo := next.winInfo
		winID := next.windowID
		next.mu.Unlock()
		b.mu.Lock()
		b.video, b.videoErr, b.tried = next, nil, time.Now()
		b.inputDID, b.inputWID = req.Display, req.Window
		b.mu.Unlock()
		if winID != "" {
			b.targetWindowInput(winInfo)
		} else {
			b.targetInput(req.Display)
		}
		video = next
	}
	b.mu.Lock()
	changed := req.Display != b.inputDID || req.Window != b.inputWID
	if changed {
		b.inputDID = req.Display
		b.inputWID = req.Window
	}
	b.mu.Unlock()
	if changed {
		if req.Window != "" {
			if found, ok := lookupPlatformWindow(req.Window); ok {
				b.targetWindowInput(found)
			}
		} else {
			b.targetInput(req.Display)
		}
	}
	frame, err := video.Capture(ctx, req)
	if err != nil && !errors.Is(err, context.Canceled) {
		b.mu.Lock()
		if b.video == video {
			b.video = nil
			b.videoErr = err
			b.tried = time.Now()
		}
		b.mu.Unlock()
		_ = video.Close()
	}
	return frame, err
}

func (b *planckDesktopBackend) RequestKeyframe() {
	b.mu.Lock()
	video := b.video
	b.mu.Unlock()
	if video != nil {
		video.RequestKeyframe()
	}
}

func (b *planckDesktopBackend) targetInput(displayID string) {
	b.mu.Lock()
	b.window = WindowInfo{}
	b.mu.Unlock()
	displays, err := planckDisplays()
	if err != nil || len(displays) == 0 {
		return
	}
	d := planckDeviceForID(displays, displayID)
	minX, minY, maxX, maxY := planckDesktopBounds(displays)
	b.input.SetTarget(d, minX, minY, maxX-minX, maxY-minY)
}

func (b *planckDesktopBackend) targetWindowInput(win WindowInfo) {
	b.mu.Lock()
	b.window = win
	b.mu.Unlock()
	displays, err := planckDisplays()
	if err != nil || len(displays) == 0 {
		return
	}
	minX, minY, maxX, maxY := planckDesktopBounds(displays)
	b.input.SetTarget(DisplayInfo{
		ID: win.ID, Name: win.Title, X: win.X, Y: win.Y,
		Width: win.Width, Height: win.Height,
	}, minX, minY, maxX-minX, maxY-minY)
}

func (b *planckDesktopBackend) DisplayID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.video == nil {
		return ""
	}
	return b.video.DisplayID()
}

func (b *planckDesktopBackend) WindowState() (string, string, string) {
	b.mu.Lock()
	v := b.video
	b.mu.Unlock()
	if v == nil {
		return "", "", ""
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.windowID, v.winInfo.Title, v.winInfo.App
}

func (b *planckDesktopBackend) SendInput(ctx context.Context, ev InputEvent, width, height int) error {
	return b.input.Send(ctx, ev, width, height)
}

func (b *planckDesktopBackend) Close() error {
	b.mu.Lock()
	video := b.video
	b.video = nil
	b.mu.Unlock()
	var err error
	if video != nil {
		err = video.Close()
	}
	if ierr := b.input.Close(); err == nil {
		err = ierr
	}
	return err
}
