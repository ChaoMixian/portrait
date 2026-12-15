//go:build darwin && !android && !ios

// Package sck captures a macOS display with ScreenCaptureKit through purego,
// with no cgo. ScreenCaptureKit calls back on a GCD serial queue thread; the
// callback runs Go code directly on that foreign thread.
package screen

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var (
	sckLib = func() uintptr {
		h, err := purego.Dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		return h
	}()

	dispatchQueueCreate                     func(label string, attr uintptr) uintptr
	cmSampleBufferGetImageBuffer            func(sbuf uintptr) uintptr
	cmSampleBufferGetSampleAttachmentsArray func(sbuf uintptr, create bool) uintptr
	cgPreflightScreenCaptureAccess          func() bool
	cgMainDisplayID                         func() uint32
	cgDisplayCopyDisplayMode                func(display uint32) uintptr
	cgDisplayModeGetPixelWidth              func(mode uintptr) uint
	cgDisplayModeGetPixelHeight             func(mode uintptr) uint
	cgDisplayModeGetRefreshRate             func(mode uintptr) float64
	cgDisplayModeRelease                    func(mode uintptr)
	cgDisplayBounds                         func(display uint32) cgRect

	keyStatus, keyDisplayTime uintptr
)

func init() {
	Register(&dispatchQueueCreate, System, "dispatch_queue_create")
	Register(&cmSampleBufferGetImageBuffer, CoreMedia, "CMSampleBufferGetImageBuffer")
	Register(&cmSampleBufferGetSampleAttachmentsArray, CoreMedia, "CMSampleBufferGetSampleAttachmentsArray")
	Register(&cgPreflightScreenCaptureAccess, CoreGraphics, "CGPreflightScreenCaptureAccess")
	Register(&cgMainDisplayID, CoreGraphics, "CGMainDisplayID")
	Register(&cgDisplayCopyDisplayMode, CoreGraphics, "CGDisplayCopyDisplayMode")
	Register(&cgDisplayModeGetPixelWidth, CoreGraphics, "CGDisplayModeGetPixelWidth")
	Register(&cgDisplayModeGetPixelHeight, CoreGraphics, "CGDisplayModeGetPixelHeight")
	Register(&cgDisplayModeGetRefreshRate, CoreGraphics, "CGDisplayModeGetRefreshRate")
	Register(&cgDisplayModeRelease, CoreGraphics, "CGDisplayModeRelease")
	Register(&cgDisplayBounds, CoreGraphics, "CGDisplayBounds")
	keyStatus = Const(sckLib, "SCStreamFrameInfoStatus")
	keyDisplayTime = Const(sckLib, "SCStreamFrameInfoDisplayTime")
}

// Allowed reports whether this process (or its responsible parent) holds the
// Screen Recording permission.
func sckAllowed() bool { return cgPreflightScreenCaptureAccess() }

func sel(s string) objc.SEL { return objc.RegisterName(s) }

func nsError(err objc.ID) error {
	if err == 0 {
		return nil
	}
	desc := err.Send(sel("localizedDescription"))
	return errors.New(goString(desc))
}

func goString(ns objc.ID) string {
	if ns == 0 {
		return ""
	}
	p := objc.Send[*byte](ns, sel("UTF8String"))
	if p == nil {
		return ""
	}
	var b []byte
	for i := uintptr(0); ; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// Sample is one delivered frame. Pixels is a retained CVPixelBufferRef that
// the receiver must release with CFRelease.
type sckSample struct {
	Pixels      uintptr
	DisplayTime int64 // mach-clock ns when the frame was shown
	Delivered   int64 // mach-clock ns when the callback started
}

type sckStats struct {
	Complete, Idle, Other, Dropped int
}

type sckSource struct {
	stream objc.ID
	output objc.ID
	width  int
	height int
	format uint32
	frames chan sckSample

	mu    sync.Mutex
	stats sckStats
	cur   sckSample
}

var (
	classOnce sync.Once
	classErr  error
	sources   sync.Map // output ID -> *sckSource
)

type cgPoint struct{ X, Y float64 }

type cgRect struct {
	Origin cgPoint
	Size   struct{ W, H float64 }
}

func registerClass() {
	_, classErr = objc.RegisterClass("PortraitStreamOutput", objc.GetClass("NSObject"),
		[]*objc.Protocol{objc.GetProtocol("SCStreamOutput")}, nil,
		[]objc.MethodDef{{
			Cmd: sel("stream:didOutputSampleBuffer:ofType:"),
			Fn:  didOutput,
		}})
}

func didOutput(self objc.ID, _ objc.SEL, _ objc.ID, sbuf uintptr, kind int) {
	delivered := Now()
	v, ok := sources.Load(self)
	if !ok || kind != 0 {
		return
	}
	s := v.(*sckSource)
	status, display := int64(-1), int64(0)
	if arr := cmSampleBufferGetSampleAttachmentsArray(sbuf, false); arr != 0 && CFArrayGetCount(arr) > 0 {
		d := CFArrayGetValueAtIndex(arr, 0)
		status, _ = NumberInt64(CFDictionaryGetValue(d, keyStatus))
		if t, ok := NumberInt64(CFDictionaryGetValue(d, keyDisplayTime)); ok {
			display = Nanos(uint64(t))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch status {
	case 0:
		s.stats.Complete++
	case 1:
		s.stats.Idle++
		return
	default:
		s.stats.Other++
		return
	}
	pb := cmSampleBufferGetImageBuffer(sbuf)
	if pb == 0 {
		return
	}
	CFRetain(pb)
	// Latest-frame-wins mailbox: evict any unread stale frame so capture latency stays minimal.
	select {
	case old := <-s.frames:
		s.stats.Dropped++
		CFRelease(old.Pixels)
	default:
	}
	select {
	case s.frames <- sckSample{Pixels: pb, DisplayTime: display, Delivered: delivered}:
	default:
		s.stats.Dropped++
		CFRelease(pb)
	}
}

// errSCKNoDisplay means the display is not in ScreenCaptureKit's shareable
// content (disconnected, or the process lacks Screen Recording permission).
var errSCKNoDisplay = errors.New("sck: display not in shareable content")
var errSCKNoWindow = errors.New("sck: window not in shareable content")

// sckWindows lists capturable desktop windows via ScreenCaptureKit.
func sckWindows() ([]WindowInfo, error) {
	content, err := shareableContent()
	if err != nil {
		return nil, err
	}
	defer content.Send(sel("release"))
	windows := content.Send(sel("windows"))
	count := objc.Send[int](windows, sel("count"))
	out := make([]WindowInfo, 0, count)
	for i := 0; i < count; i++ {
		win := windows.Send(sel("objectAtIndex:"), i)
		if info, ok := sckWindowInfo(win); ok {
			out = append(out, info)
		}
	}
	return out, nil
}

func sckWindowInfo(win objc.ID) (WindowInfo, bool) {
	if win == 0 {
		return WindowInfo{}, false
	}
	if objc.Send[int](win, sel("windowLayer")) != 0 {
		return WindowInfo{}, false
	}
	frame := objc.Send[cgRect](win, sel("frame"))
	if frame.Size.W < 120 || frame.Size.H < 80 {
		return WindowInfo{}, false
	}
	onScreen := objc.Send[bool](win, sel("isOnScreen"))
	if !onScreen {
		return WindowInfo{}, false
	}
	title := goString(win.Send(sel("title")))
	appObj := win.Send(sel("owningApplication"))
	var appName, bundleID string
	var pid int
	if appObj != 0 {
		appName = goString(appObj.Send(sel("applicationName")))
		bundleID = goString(appObj.Send(sel("bundleIdentifier")))
		pid = int(objc.Send[int32](appObj, sel("processID")))
	}
	if appName == "" && title == "" {
		return WindowInfo{}, false
	}
	// Skip system chrome windows that are not user applications.
	switch bundleID {
	case "com.apple.WindowManager",
		"com.apple.dock",
		"com.apple.controlcenter",
		"com.apple.notificationcenterui",
		"com.apple.SystemUIServer",
		"com.apple.wallpaper.agent",
		"com.apple.Spotlight",
		"com.apple.loginwindow":
		return WindowInfo{}, false
	}
	wid := objc.Send[uint32](win, sel("windowID"))
	if title == "" {
		title = appName
	}
	return WindowInfo{
		ID:       strconv.FormatUint(uint64(wid), 10),
		Title:    title,
		App:      appName,
		BundleID: bundleID,
		PID:      pid,
		X:        int(frame.Origin.X),
		Y:        int(frame.Origin.Y),
		Width:    int(frame.Size.W),
		Height:   int(frame.Size.H),
		OnScreen: onScreen,
	}, true
}

// Displays lists the displays ScreenCaptureKit can capture, in pixels at
// their current mode. ID is the CGDirectDisplayID in decimal.
func sckDisplays() ([]screenDisplay, error) {
	content, err := shareableContent()
	if err != nil {
		return nil, err
	}
	defer content.Send(sel("release"))
	displays := content.Send(sel("displays"))
	main := cgMainDisplayID()
	var out []screenDisplay
	for i := 0; i < objc.Send[int](displays, sel("count")); i++ {
		id := objc.Send[uint32](displays.Send(sel("objectAtIndex:"), i), sel("displayID"))
		d := screenDisplay{ID: strconv.FormatUint(uint64(id), 10), Name: "display " + strconv.FormatUint(uint64(id), 10),
			Adapter: screenAdapter{Vendor: screenVendorApple, Name: "Apple GPU"}, Primary: id == main}
		if mode := cgDisplayCopyDisplayMode(id); mode != 0 {
			d.Width, d.Height = int(cgDisplayModeGetPixelWidth(mode)), int(cgDisplayModeGetPixelHeight(mode))
			d.Refresh = cgDisplayModeGetRefreshRate(mode)
			cgDisplayModeRelease(mode)
		}
		if bounds := cgDisplayBounds(id); bounds.Size.W > 0 && bounds.Size.H > 0 {
			scaleX := float64(d.Width) / bounds.Size.W
			scaleY := float64(d.Height) / bounds.Size.H
			d.X = int(bounds.Origin.X * scaleX)
			d.Y = int(bounds.Origin.Y * scaleY)
		}
		out = append(out, d)
	}
	return out, nil
}

// Open starts capturing the main display scaled to width x height at up to
// fps, in pixel format (BGRA or 420v).
func openSCKMain(width, height, fps int, format uint32) (*sckSource, error) {
	return openSCKDisplay(cgMainDisplayID(), width, height, fps, format)
}

// OpenDisplay is Open for the display with this CGDirectDisplayID.
func openSCKDisplay(id uint32, width, height, fps int, format uint32) (*sckSource, error) {
	classOnce.Do(registerClass)
	if classErr != nil {
		return nil, classErr
	}
	content, err := shareableContent()
	if err != nil {
		return nil, err
	}
	defer content.Send(sel("release"))
	displays := content.Send(sel("displays"))
	var display objc.ID
	for i := 0; i < objc.Send[int](displays, sel("count")); i++ {
		d := displays.Send(sel("objectAtIndex:"), i)
		if objc.Send[uint32](d, sel("displayID")) == id {
			display = d
		}
	}
	if display == 0 {
		return nil, errSCKNoDisplay
	}
	empty := objc.ID(objc.GetClass("NSArray")).Send(sel("array"))
	filter := objc.ID(objc.GetClass("SCContentFilter")).Send(sel("alloc")).Send(sel("initWithDisplay:excludingWindows:"), display, empty)
	return startSCKStream(filter, width, height, fps, format)
}

// openSCKWindow starts capturing a single desktop window independently of
// occlusion using SCContentFilter(desktopIndependentWindow:).
func openSCKWindow(windowID uint32, maxWidth, fps int, format uint32) (*sckSource, WindowInfo, error) {
	classOnce.Do(registerClass)
	if classErr != nil {
		return nil, WindowInfo{}, classErr
	}
	content, err := shareableContent()
	if err != nil {
		return nil, WindowInfo{}, err
	}
	defer content.Send(sel("release"))
	windows := content.Send(sel("windows"))
	var target objc.ID
	var info WindowInfo
	for i := 0; i < objc.Send[int](windows, sel("count")); i++ {
		w := windows.Send(sel("objectAtIndex:"), i)
		if objc.Send[uint32](w, sel("windowID")) == windowID {
			target = w
			if parsed, ok := sckWindowInfo(w); ok {
				info = parsed
			}
			break
		}
	}
	if target == 0 || info.ID == "" {
		return nil, WindowInfo{}, errSCKNoWindow
	}
	// Use 2x Retina backing when available, bounded by maxWidth and even dimensions.
	w := info.Width * 2
	h := info.Height * 2
	if w < 2 {
		w = 800
	}
	if h < 2 {
		h = 600
	}
	if maxWidth > 0 && w > maxWidth {
		h = h * maxWidth / w
		w = maxWidth
	}
	w &^= 1
	h &^= 1
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	filter := objc.ID(objc.GetClass("SCContentFilter")).Send(sel("alloc")).Send(sel("initWithDesktopIndependentWindow:"), target)
	src, err := startSCKStream(filter, w, h, fps, format)
	if err != nil {
		return nil, WindowInfo{}, err
	}
	return src, info, nil
}

func startSCKStream(filter objc.ID, width, height, fps int, format uint32) (*sckSource, error) {
	cfg := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(sel("new"))
	cfg.Send(sel("setWidth:"), uint(width))
	cfg.Send(sel("setHeight:"), uint(height))
	cfg.Send(sel("setMinimumFrameInterval:"), Time(1, int32(fps)))
	cfg.Send(sel("setPixelFormat:"), format)
	cfg.Send(sel("setQueueDepth:"), 3)
	cfg.Send(sel("setShowsCursor:"), false)
	stream := objc.ID(objc.GetClass("SCStream")).Send(sel("alloc")).Send(sel("initWithFilter:configuration:delegate:"), filter, cfg, objc.ID(0))
	filter.Send(sel("release"))
	cfg.Send(sel("release"))

	s := &sckSource{stream: stream, width: width, height: height, format: format, frames: make(chan sckSample, 1)}
	s.output = objc.ID(objc.GetClass("PortraitStreamOutput")).Send(sel("new"))
	sources.Store(s.output, s)
	queue := dispatchQueueCreate("io.portrait.sck", 0)
	var nsErr objc.ID
	if !objc.Send[bool](stream, sel("addStreamOutput:type:sampleHandlerQueue:error:"), s.output, 0, queue, unsafe.Pointer(&nsErr)) {
		return nil, fmt.Errorf("sck: addStreamOutput: %w", nsError(nsErr))
	}
	started := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, err objc.ID) { started <- nsError(err) })
	defer block.Release()
	stream.Send(sel("startCaptureWithCompletionHandler:"), block)
	select {
	case err := <-started:
		if err != nil {
			return nil, fmt.Errorf("sck: start: %w", err)
		}
	case <-time.After(5 * time.Second):
		return nil, errors.New("sck: start timed out")
	}
	return s, nil
}

func shareableContent() (objc.ID, error) {
	type result struct {
		content objc.ID
		err     error
	}
	ch := make(chan result, 1)
	block := objc.NewBlock(func(_ objc.Block, content, err objc.ID) {
		if content != 0 {
			content.Send(sel("retain"))
		}
		ch <- result{content, nsError(err)}
	})
	defer block.Release()
	objc.ID(objc.GetClass("SCShareableContent")).Send(sel("getShareableContentWithCompletionHandler:"), block)
	select {
	case r := <-ch:
		if r.err != nil {
			return 0, fmt.Errorf("sck: shareable content: %w", r.err)
		}
		return r.content, nil
	case <-time.After(5 * time.Second):
		return 0, errors.New("sck: shareable content timed out")
	}
}

// NextSample waits for the next complete frame.
func (s *sckSource) NextSample(timeout time.Duration) (sckSample, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case f := <-s.frames:
		return f, nil
	case <-timer.C:
		return sckSample{}, errScreenTimeout
	}
}

// Next adapts NextSample to screenSource. Presented and Acquired are
// mach-clock nanoseconds.
func (s *sckSource) Next(timeout time.Duration) (screenFrame, error) {
	smp, err := s.NextSample(timeout)
	if err != nil {
		return screenFrame{}, err
	}
	s.Release()
	s.cur = smp
	f := screenFormatBGRA8
	if s.format == 0x34323076 {
		f = screenFormatNV12
	}
	return screenFrame{Surface: smp.Pixels, Format: f, Width: s.width, Height: s.height,
		Presented: time.Duration(smp.DisplayTime), Acquired: time.Duration(smp.Delivered)}, nil
}

func (s *sckSource) Release() error {
	if s.cur.Pixels != 0 {
		CFRelease(s.cur.Pixels)
		s.cur = sckSample{}
	}
	return nil
}

func (s *sckSource) Stats() sckStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *sckSource) Close() error {
	done := make(chan struct{}, 1)
	block := objc.NewBlock(func(_ objc.Block, _ objc.ID) { done <- struct{}{} })
	defer block.Release()
	s.stream.Send(sel("stopCaptureWithCompletionHandler:"), block)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	s.Release()
	for {
		select {
		case old := <-s.frames:
			CFRelease(old.Pixels)
		default:
			sources.Delete(s.output)
			return nil
		}
	}
}

var _ screenSource = (*sckSource)(nil)
