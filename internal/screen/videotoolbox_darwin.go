//go:build (darwin) && !android && !ios

// Package screen drives Apple VideoToolbox hardware HEVC encode and decode
// through purego, with no cgo. Output and decode callbacks arrive on
// VideoToolbox's own threads and hand off to Go over channels.
package screen

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	codecHEVC = 0x68766331 // 'hvc1'
	codecH264 = 0x61766331 // 'avc1'

	PixelBGRA = 0x42475241 // 'BGRA'
	Pixel420v = 0x34323076 // '420v' NV12 video range
	PixelX420 = 0x78343230 // 'x420' 10-bit 4:2:0 video range (P010 layout)
	PixelL10r = 0x6c313072 // 'l10r' ARGB 2:10:10:10 little endian
)

var (
	vtCompressionSessionCreate                func(alloc uintptr, w, h int32, codec uint32, spec, srcAttrs, outAlloc, cb, refcon uintptr, out *uintptr) int32
	vtSessionSetProperty                      func(s, key, value uintptr) int32
	vtCompressionSessionPrepareToEncodeFrames func(s uintptr) int32
	vtCompressionSessionEncodeFrame           func(s, image uintptr, pts, dur CMTime, props, refcon uintptr, flags *uint32) int32
	vtCompressionSessionCompleteFrames        func(s uintptr, until CMTime) int32
	vtCompressionSessionInvalidate            func(s uintptr)
	vtDecompressionSessionCreate              func(alloc, format, spec, dstAttrs uintptr, cb unsafe.Pointer, out *uintptr) int32
	vtDecompressionSessionDecodeFrame         func(s, sbuf uintptr, flags uint32, refcon uintptr, infoOut *uint32) int32
	vtDecompressionSessionInvalidate          func(s uintptr)
	vtIsHardwareDecodeSupported               func(codec uint32) bool

	cmSampleBufferGetFormatDescription func(sbuf uintptr) uintptr
	cmSampleBufferGetDataBuffer        func(sbuf uintptr) uintptr
	cmBlockBufferGetDataLength         func(bb uintptr) uint
	cmBlockBufferCopyDataBytes         func(bb uintptr, offset, length uint, dst unsafe.Pointer) int32

	cvPixelBufferCreate                func(alloc uintptr, w, h uint, format uint32, attrs uintptr, out *uintptr) int32
	cvPixelBufferLockBaseAddress       func(pb uintptr, flags uint64) int32
	cvPixelBufferUnlockBaseAddress     func(pb uintptr, flags uint64) int32
	cvPixelBufferGetBaseAddressOfPlane func(pb uintptr, plane uint) uintptr
	cvPixelBufferGetBytesPerRowOfPlane func(pb uintptr, plane uint) uint
	cvPixelBufferGetPlaneCount         func(pb uintptr) uint
	cvPixelBufferGetHeightOfPlane      func(pb uintptr, plane uint) uint
	cvPixelBufferGetBaseAddress        func(pb uintptr) uintptr
	cvPixelBufferGetBytesPerRow        func(pb uintptr) uint
	cvPixelBufferGetHeight             func(pb uintptr) uint
)

var keys struct {
	requireHW, lowLatency, realTime, allowReorder, profileLevel, avgBitrate, expectedFPS,
	maxKeyInterval, prioritizeSpeed, maxFrameDelay, dataRateLimits, notSync,
	ioSurfaceProps, pixelFormat, width, height uintptr
	hevcMain, hevcMain10, hevcMain42210 uintptr
	h264High                            uintptr
	forceKeyFrame                       uintptr
}

func init() {
	Register(&vtCompressionSessionCreate, VideoToolbox, "VTCompressionSessionCreate")
	Register(&vtSessionSetProperty, VideoToolbox, "VTSessionSetProperty")
	Register(&vtCompressionSessionPrepareToEncodeFrames, VideoToolbox, "VTCompressionSessionPrepareToEncodeFrames")
	Register(&vtCompressionSessionEncodeFrame, VideoToolbox, "VTCompressionSessionEncodeFrame")
	Register(&vtCompressionSessionCompleteFrames, VideoToolbox, "VTCompressionSessionCompleteFrames")
	Register(&vtCompressionSessionInvalidate, VideoToolbox, "VTCompressionSessionInvalidate")
	Register(&vtDecompressionSessionCreate, VideoToolbox, "VTDecompressionSessionCreate")
	Register(&vtDecompressionSessionDecodeFrame, VideoToolbox, "VTDecompressionSessionDecodeFrame")
	Register(&vtDecompressionSessionInvalidate, VideoToolbox, "VTDecompressionSessionInvalidate")
	Register(&vtIsHardwareDecodeSupported, VideoToolbox, "VTIsHardwareDecodeSupported")
	Register(&cmSampleBufferGetFormatDescription, CoreMedia, "CMSampleBufferGetFormatDescription")
	Register(&cmSampleBufferGetDataBuffer, CoreMedia, "CMSampleBufferGetDataBuffer")
	Register(&cmBlockBufferGetDataLength, CoreMedia, "CMBlockBufferGetDataLength")
	Register(&cmBlockBufferCopyDataBytes, CoreMedia, "CMBlockBufferCopyDataBytes")
	Register(&cvPixelBufferCreate, CoreVideo, "CVPixelBufferCreate")
	Register(&cvPixelBufferLockBaseAddress, CoreVideo, "CVPixelBufferLockBaseAddress")
	Register(&cvPixelBufferUnlockBaseAddress, CoreVideo, "CVPixelBufferUnlockBaseAddress")
	Register(&cvPixelBufferGetBaseAddressOfPlane, CoreVideo, "CVPixelBufferGetBaseAddressOfPlane")
	Register(&cvPixelBufferGetBytesPerRowOfPlane, CoreVideo, "CVPixelBufferGetBytesPerRowOfPlane")
	Register(&cvPixelBufferGetPlaneCount, CoreVideo, "CVPixelBufferGetPlaneCount")
	Register(&cvPixelBufferGetHeightOfPlane, CoreVideo, "CVPixelBufferGetHeightOfPlane")
	Register(&cvPixelBufferGetBaseAddress, CoreVideo, "CVPixelBufferGetBaseAddress")
	Register(&cvPixelBufferGetBytesPerRow, CoreVideo, "CVPixelBufferGetBytesPerRow")
	Register(&cvPixelBufferGetHeight, CoreVideo, "CVPixelBufferGetHeight")

	vt, cv, cm := VideoToolbox, CoreVideo, CoreMedia
	keys.requireHW = Const(vt, "kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder")
	keys.lowLatency = Const(vt, "kVTVideoEncoderSpecification_EnableLowLatencyRateControl")
	keys.realTime = Const(vt, "kVTCompressionPropertyKey_RealTime")
	keys.allowReorder = Const(vt, "kVTCompressionPropertyKey_AllowFrameReordering")
	keys.profileLevel = Const(vt, "kVTCompressionPropertyKey_ProfileLevel")
	keys.avgBitrate = Const(vt, "kVTCompressionPropertyKey_AverageBitRate")
	keys.expectedFPS = Const(vt, "kVTCompressionPropertyKey_ExpectedFrameRate")
	keys.maxKeyInterval = Const(vt, "kVTCompressionPropertyKey_MaxKeyFrameInterval")
	keys.prioritizeSpeed = Const(vt, "kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality")
	keys.maxFrameDelay = Const(vt, "kVTCompressionPropertyKey_MaxFrameDelayCount")
	keys.hevcMain = Const(vt, "kVTProfileLevel_HEVC_Main_AutoLevel")
	keys.hevcMain10 = Const(vt, "kVTProfileLevel_HEVC_Main10_AutoLevel")
	keys.h264High = Const(vt, "kVTProfileLevel_H264_High_AutoLevel")
	if HasSym(vt, "kVTProfileLevel_HEVC_Main42210_AutoLevel") {
		keys.hevcMain42210 = Const(vt, "kVTProfileLevel_HEVC_Main42210_AutoLevel")
	}
	keys.forceKeyFrame = Const(vt, "kVTEncodeFrameOptionKey_ForceKeyFrame")
	keys.notSync = Const(cm, "kCMSampleAttachmentKey_NotSync")
	keys.ioSurfaceProps = Const(cv, "kCVPixelBufferIOSurfacePropertiesKey")
	keys.pixelFormat = Const(cv, "kCVPixelBufferPixelFormatTypeKey")
	keys.width = Const(cv, "kCVPixelBufferWidthKey")
	keys.height = Const(cv, "kCVPixelBufferHeightKey")
}

// output is one finished frame from the encoder callback thread.
type output struct {
	status int32
	sbuf   uintptr // retained; the receiver releases it
	doneAt int64
}

// sessions maps a callback refcon to its encoder so the single C callback can
// route frames without passing Go pointers through C.
var (
	sessionsMu sync.Mutex
	sessions   = map[uintptr]*vtEncoder{}
	nextRef    uintptr
	encodeCB   uintptr
	cbOnce     sync.Once
)

func encodeCallback(refcon, srcRefcon uintptr, status int32, flags uint32, sbuf uintptr) {
	sessionsMu.Lock()
	e := sessions[refcon]
	sessionsMu.Unlock()
	if e == nil {
		return
	}
	if sbuf != 0 {
		CFRetain(sbuf)
	}
	e.out <- output{status: status, sbuf: sbuf, doneAt: Now()}
}

type vtEncoder struct {
	session uintptr
	ref     uintptr
	cfg     videoConfig
	out     chan output
	frame   int64
	// forceKey is the frame properties dictionary that forces a keyframe.
	forceKey uintptr
	// Keep is set by callers that want the CMSampleBuffer of the last packet
	// (to feed a decoder); they release it.
	Keep       bool
	LastSample uintptr
	LastDone   int64
	LowLatency bool
}

// Open creates a hardware HEVC compression session. 4:4:4 is refused: Apple
// silicon exposes HEVC 4:2:0 and 4:2:2 only. Frames passed to Encode are
// CVPixelBuffers backed by IOSurfaces.
func openVTEncoder(cfg videoConfig) (*vtEncoder, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Codec != videoHEVC && cfg.Codec != videoH264 {
		return nil, fmt.Errorf("%w: VideoToolbox supports HEVC and H.264", errVideoUnsupported)
	}
	if cfg.Codec == videoH264 && cfg.Chroma.TenBit() {
		return nil, fmt.Errorf("%w: VideoToolbox H.264 is 8-bit only", errVideoUnsupported)
	}
	if cfg.Chroma.Full() {
		return nil, fmt.Errorf("%w: no HEVC 4:4:4 encoder on Apple silicon", errVideoUnsupported)
	}
	if cfg.IntraRefreshPeriod > 0 || cfg.SubFrame || cfg.Slices > 1 {
		return nil, fmt.Errorf("%w: VideoToolbox intra refresh, slices and sub-frame output", errVideoUnsupported)
	}
	cbOnce.Do(func() { encodeCB = purego.NewCallback(encodeCallback) })
	e := &vtEncoder{cfg: cfg, out: make(chan output, 8)}
	e.forceKey = Dict(keys.forceKeyFrame, KCFBooleanTrue)
	sessionsMu.Lock()
	nextRef++
	e.ref = nextRef
	sessions[e.ref] = e
	sessionsMu.Unlock()

	create := func(lowLatency bool) int32 {
		spec := Dict(keys.requireHW, KCFBooleanTrue)
		if lowLatency {
			CFDictionarySetValue(spec, keys.lowLatency, KCFBooleanTrue)
		}
		defer CFRelease(spec)
		codec := uint32(codecHEVC)
		if cfg.Codec == videoH264 {
			codec = codecH264
		}
		return vtCompressionSessionCreate(0, int32(cfg.Width), int32(cfg.Height), codec, spec, 0, 0, encodeCB, e.ref, &e.session)
	}
	e.LowLatency = true
	if st := create(true); st != 0 {
		e.LowLatency = false
		if st2 := create(false); st2 != 0 {
			e.Close()
			return nil, fmt.Errorf("vt: VTCompressionSessionCreate: %d (low-latency attempt %d)", st2, st)
		}
	}
	profile := keys.hevcMain
	if cfg.Codec == videoH264 {
		profile = keys.h264High
	} else if cfg.Chroma.TenBit() {
		profile = keys.hevcMain10
	}
	bitrate := Int(int64(cfg.BitrateKbps) * 1000)
	fps := Float(float64(cfg.FPS))
	keyInt := Int(1 << 30)
	zero := Int(0)
	defer func() {
		for _, r := range []uintptr{bitrate, fps, keyInt, zero} {
			CFRelease(r)
		}
	}()
	props := []struct {
		name     string
		key, val uintptr
		optional bool
	}{
		{"RealTime", keys.realTime, KCFBooleanTrue, false},
		{"AllowFrameReordering", keys.allowReorder, KCFBooleanFalse, false},
		{"ProfileLevel", keys.profileLevel, profile, false},
		{"AverageBitRate", keys.avgBitrate, bitrate, false},
		{"ExpectedFrameRate", keys.expectedFPS, fps, false},
		{"MaxKeyFrameInterval", keys.maxKeyInterval, keyInt, false},
		{"PrioritizeEncodingSpeedOverQuality", keys.prioritizeSpeed, KCFBooleanFalse, true},
		{"MaxFrameDelayCount", keys.maxFrameDelay, zero, true},
	}
	for _, p := range props {
		if st := vtSessionSetProperty(e.session, p.key, p.val); st != 0 && !p.optional {
			e.Close()
			return nil, fmt.Errorf("vt: set %s: %d", p.name, st)
		}
	}
	if st := vtCompressionSessionPrepareToEncodeFrames(e.session); st != 0 {
		e.Close()
		return nil, fmt.Errorf("vt: prepare: %d", st)
	}
	return e, nil
}

func (e *vtEncoder) Caps() videoCaps {
	return videoCaps{Codecs: []videoCodec{videoHEVC, videoH264},
		Chroma: map[videoCodec][]videoChroma{
			videoHEVC: {videoNV12, videoP010},
			videoH264: {videoNV12},
		}}
}

// Encode submits a CVPixelBuffer (frame.Surface) and waits for its output.
func (e *vtEncoder) Encode(f screenFrame, forceKey bool, dst []byte) (videoPacket, error) {
	pts := Time(e.frame, int32(e.cfg.FPS))
	e.frame++
	var flags uint32
	var props uintptr
	if forceKey {
		props = e.forceKey
	}
	if st := vtCompressionSessionEncodeFrame(e.session, f.Surface, pts, CMTime{}, props, 0, &flags); st != 0 {
		return videoPacket{}, fmt.Errorf("vt: encode frame: %d", st)
	}
	o := <-e.out
	if o.status != 0 {
		return videoPacket{}, fmt.Errorf("vt: callback status %d", o.status)
	}
	if o.sbuf == 0 {
		return videoPacket{}, errVideoDropped
	}
	bb := cmSampleBufferGetDataBuffer(o.sbuf)
	n := cmBlockBufferGetDataLength(bb)
	if uint(cap(dst)) < n {
		dst = make([]byte, n)
	}
	dst = dst[:n]
	cmBlockBufferCopyDataBytes(bb, 0, n, unsafe.Pointer(&dst[0]))
	pkt := videoPacket{Data: dst, Keyframe: isKey(o.sbuf), PTS: pts.Value}
	e.LastDone = o.doneAt
	if e.Keep {
		e.LastSample = o.sbuf
	} else {
		CFRelease(o.sbuf)
	}
	return pkt, nil
}

func isKey(sbuf uintptr) bool {
	arr := cmSampleBufferGetSampleAttachmentsArray(sbuf, false)
	if arr == 0 || CFArrayGetCount(arr) == 0 {
		return true
	}
	d := CFArrayGetValueAtIndex(arr, 0)
	v := CFDictionaryGetValue(d, keys.notSync)
	return v == 0 || v == KCFBooleanFalse
}

func (e *vtEncoder) SetBitrate(kbps int) error {
	if kbps <= 0 {
		return fmt.Errorf("vt: bitrate %d must be positive", kbps)
	}
	b := Int(int64(kbps) * 1000)
	defer CFRelease(b)
	if st := vtSessionSetProperty(e.session, keys.avgBitrate, b); st != 0 {
		return fmt.Errorf("vt: set bitrate: %d", st)
	}
	return nil
}

func (e *vtEncoder) Close() error {
	if e.session != 0 {
		vtCompressionSessionInvalidate(e.session)
		CFRelease(e.session)
		e.session = 0
	}
	if e.forceKey != 0 {
		CFRelease(e.forceKey)
		e.forceKey = 0
	}
	sessionsMu.Lock()
	delete(sessions, e.ref)
	sessionsMu.Unlock()
	return nil
}

var _ videoEncoder = (*vtEncoder)(nil)
