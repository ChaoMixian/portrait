//go:build windows

package screen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode"

	"golang.org/x/sys/windows"
)

const (
	mfVersion     = 0x20070
	mfStartupLite = 1

	coinitMultithreaded = 0
	clsctxInprocServer  = 1

	attrSetUINT32 = 21
	attrSetUINT64 = 22
	attrSetGUID   = 24

	mftGetAttributes                 = 8
	mftGetOutputStreamInfo           = 7
	mftSetInputType                  = 15
	mftSetOutputType                 = 16
	mftProcessMessage                = 23
	mftProcessInput                  = 24
	mftProcessOutput                 = 25
	mftMessageFlush                  = 0
	mftMessageBeginStreaming         = 0x10000000
	mftMessageStartOfStream          = 0x10000003
	mftOutputStreamProvides          = 0x100
	mfNeedMoreInput           uint32 = 0xc00d6d72
	mfNotAccepting            uint32 = 0xc00d36b5
	interlaceProgressive             = 2
	codecAPIForceKeyFrame            = 6
	variantTypeUINT32                = 19
	sampleSetSampleTime              = 36
	sampleSetSampleDuration          = 38
	sampleGetSampleTime              = 35
	sampleGetBufferByIndex           = 40
	sampleAddBuffer                  = 42
	mediaBufferLock                  = 3
	mediaBufferUnlock                = 4
	mediaBufferCurrentLength         = 5
	mediaBufferSetCurrentSize        = 6
)

var (
	mfplat                   = windows.NewLazySystemDLL("mfplat.dll")
	procMFStartup            = mfplat.NewProc("MFStartup")
	procMFCreateMediaType    = mfplat.NewProc("MFCreateMediaType")
	procMFCreateSample       = mfplat.NewProc("MFCreateSample")
	procMFCreateMemoryBuffer = mfplat.NewProc("MFCreateMemoryBuffer")
	ole32                    = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance     = ole32.NewProc("CoCreateInstance")
	mfStartOnce              sync.Once
	mfStartErr               error
)

var (
	clsidCMSH264EncoderMFT = mfGUID(0x6ca50344, 0x051a, 0x4ded, 0x97, 0x79, 0xa4, 0x33, 0x05, 0x16, 0x5e, 0x35)
	iidIMFTransform        = mfGUID(0xbf94c121, 0x5b05, 0x4e6f, 0x80, 0x00, 0xba, 0x59, 0x89, 0x61, 0x41, 0x4d)
	iidICodecAPI           = mfGUID(0x901db4c7, 0x31ce, 0x41a2, 0x85, 0xdc, 0x8f, 0xa8, 0xbf, 0x41, 0xd9, 0x04)

	mfMediaTypeVideo   = mfGUID(0x73646976, 0x0000, 0x0010, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71)
	mfVideoFormatH264  = mfVideoFormat(0x34363248)
	mfVideoFormatNV12  = mfVideoFormat(0x3231564e)
	mfMTMajorType      = mfGUID(0x48eba18e, 0xf8c9, 0x4687, 0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f)
	mfMTSubtype        = mfGUID(0xf7e34c9a, 0x42e8, 0x4714, 0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5)
	mfMTFrameSize      = mfGUID(0x1652c33d, 0xd6b2, 0x4012, 0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d)
	mfMTFrameRate      = mfGUID(0xc459a2e8, 0x3d2c, 0x4e44, 0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0)
	mfMTInterlaceMode  = mfGUID(0xe2724bb8, 0xe676, 0x4806, 0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd)
	mfMTPixelAspect    = mfGUID(0xc6376a1e, 0x8d0a, 0x4027, 0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6)
	mfMTAvgBitrate     = mfGUID(0x20332624, 0xfb0d, 0x4d9e, 0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e)
	mfLowLatency       = mfGUID(0x9c27891a, 0xed7a, 0x40e1, 0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee)
	mfCodecRateControl = mfGUID(0x1c0608e9, 0x370c, 0x4710, 0x8a, 0x58, 0xcb, 0x61, 0x81, 0xc4, 0x24, 0x23)
	mfCodecMeanBitrate = mfGUID(0xf7222374, 0x2144, 0x4815, 0xb5, 0x50, 0xa3, 0x7f, 0x8e, 0x12, 0xee, 0x52)
	mfCodecGOP         = mfGUID(0x95f31b26, 0x95a4, 0x41aa, 0x93, 0x03, 0x24, 0x6a, 0x7f, 0xc6, 0xee, 0xf1)
	mfCodecForceKey    = mfGUID(0x398c1b98, 0x8353, 0x475a, 0x9e, 0xf2, 0x8f, 0x26, 0x5d, 0x26, 0x03, 0x45)
)

type mfH264Encoder struct {
	dev uintptr
	ctx uintptr

	mft     uintptr
	codec   uintptr
	read    *d3d11Readback
	outSize uint32
	provide bool

	width   int
	height  int
	fps     int
	bitrate int
	frame   int64

	nv12  []byte
	annex []byte
}

func planckSoftwareEncoder(cfg encode.Config, src *display.Source) (encode.Encoder, error) {
	if cfg.Codec != encode.H264 {
		return nil, encode.ErrUnsupported
	}
	return newMFH264Encoder(cfg, src)
}

func newMFH264Encoder(cfg encode.Config, src *display.Source) (*mfH264Encoder, error) {
	runtime.LockOSThread()
	ok := false
	defer func() {
		if !ok {
			runtime.UnlockOSThread()
		}
	}()
	if src == nil || src.Device.Handle == 0 {
		return nil, encode.ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.FPS <= 0 || cfg.BitrateKbps <= 0 {
		return nil, encode.ErrUnsupported
	}
	if err := mfStartup(); err != nil {
		return nil, err
	}
	_ = windows.CoInitializeEx(0, coinitMultithreaded)
	var ctx uintptr
	comCall(src.Device.Handle, slotDevImmediateContext, uintptr(unsafe.Pointer(&ctx)))
	if ctx == 0 {
		return nil, errors.New("screen: no D3D11 immediate context for software encoding")
	}
	e := &mfH264Encoder{
		dev:     src.Device.Handle,
		ctx:     ctx,
		read:    newD3D11Readback(src.Device.Handle, ctx),
		width:   cfg.Width,
		height:  cfg.Height,
		fps:     cfg.FPS,
		bitrate: cfg.BitrateKbps,
	}
	var mft uintptr
	if hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCMSH264EncoderMFT)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIMFTransform)),
		uintptr(unsafe.Pointer(&mft)),
	); int32(hr) < 0 || mft == 0 {
		e.Close()
		return nil, errors.New("screen: Media Foundation H.264 encoder is unavailable")
	}
	e.mft = mft
	if err := e.configure(); err != nil {
		e.Close()
		return nil, err
	}
	ok = true
	return e, nil
}

func (e *mfH264Encoder) configure() error {
	var attrs uintptr
	if hr := comCall(e.mft, mftGetAttributes, uintptr(unsafe.Pointer(&attrs)), 0); int32(hr) >= 0 && attrs != 0 {
		_ = mfSetU32(attrs, &mfLowLatency, 1)
		comRelease(attrs)
	}
	if err := e.setMediaTypes(); err != nil {
		return err
	}
	var info [3]uint32
	if hr := comCall(e.mft, mftGetOutputStreamInfo, 0, uintptr(unsafe.Pointer(&info[0]))); int32(hr) >= 0 {
		e.provide = info[0]&mftOutputStreamProvides != 0
		e.outSize = info[1]
	}
	if e.outSize == 0 {
		e.outSize = 2 << 20
	}
	if codec, err := mfQueryInterface(e.mft, &iidICodecAPI); err == nil {
		e.codec = codec
		_ = mfSetCodecU32(e.codec, &mfCodecRateControl, 0)
		_ = mfSetCodecU32(e.codec, &mfCodecMeanBitrate, uint32(e.bitrate*1000))
		_ = mfSetCodecU32(e.codec, &mfCodecGOP, uint32(max(e.fps*2, 30)))
	}
	comCall(e.mft, mftProcessMessage, mftMessageBeginStreaming, 0)
	comCall(e.mft, mftProcessMessage, mftMessageStartOfStream, 0)
	return nil
}

func (e *mfH264Encoder) setMediaTypes() error {
	out, err := mfMediaType(e.width, e.height, e.fps, e.bitrate, &mfVideoFormatH264)
	if err != nil {
		return err
	}
	defer comRelease(out)
	if hr := comCall(e.mft, mftSetOutputType, 0, out, 0); int32(hr) < 0 {
		return errors.New("screen: MF H.264 output type rejected")
	}
	in, err := mfMediaType(e.width, e.height, e.fps, 0, &mfVideoFormatNV12)
	if err != nil {
		return err
	}
	defer comRelease(in)
	if hr := comCall(e.mft, mftSetInputType, 0, in, 0); int32(hr) < 0 {
		return errors.New("screen: MF NV12 input type rejected")
	}
	return nil
}

func (e *mfH264Encoder) Caps() encode.Caps {
	return encode.Caps{
		Codecs:    []encode.Codec{encode.H264},
		Chroma:    map[encode.Codec][]encode.Chroma{encode.H264: []encode.Chroma{encode.NV12}},
		MaxWidth:  4096,
		MaxHeight: 2160,
		Engines:   1,
	}
}

func (e *mfH264Encoder) Encode(frame capture.Frame, forceKey bool, dst []byte) (encode.Packet, error) {
	bgra, err := e.read.Read(frame)
	if err != nil {
		return encode.Packet{}, err
	}
	e.nv12 = bgraToNV12(bgra, frame.Width, frame.Height, e.nv12)
	if e.width != frame.Width || e.height != frame.Height {
		return encode.Packet{}, encode.ErrUnsupported
	}
	if forceKey {
		_ = mfSetCodecU32(e.codec, &mfCodecForceKey, 1)
	}
	pts := e.frame * int64(10_000_000/max(e.fps, 1))
	sample, buffer, err := mfSample(e.nv12, pts, int64(10_000_000/max(e.fps, 1)))
	if err != nil {
		return encode.Packet{}, err
	}
	defer comRelease(sample)
	defer comRelease(buffer)
	hr := comCall(e.mft, mftProcessInput, 0, sample, 0)
	if uint32(hr) == mfNotAccepting {
		if _, _, err := e.output(); err != nil {
			return encode.Packet{}, err
		}
		hr = comCall(e.mft, mftProcessInput, 0, sample, 0)
	}
	if forceKey {
		_ = mfSetCodecU32(e.codec, &mfCodecForceKey, 0)
	}
	if int32(hr) < 0 {
		return encode.Packet{}, fmt.Errorf("screen: MF H.264 ProcessInput failed (0x%08x)", uint32(hr))
	}
	e.frame++
	packet, ok, err := e.output()
	if err != nil || !ok {
		return encode.Packet{}, err
	}
	return packet, nil
}

func (e *mfH264Encoder) output() (encode.Packet, bool, error) {
	var data [4]uintptr
	var ownSample uintptr
	var ownBuffer uintptr
	if !e.provide {
		var err error
		ownBuffer, err = mfMemoryBuffer(e.outSize)
		if err != nil {
			return encode.Packet{}, false, err
		}
		ownSample, err = mfCreateSample()
		if err != nil {
			comRelease(ownBuffer)
			return encode.Packet{}, false, err
		}
		comCall(ownSample, sampleAddBuffer, ownBuffer, 0)
		data[1] = ownSample
	}
	var status uint32
	hr := comCall(e.mft, mftProcessOutput, 0, 1, uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&status)))
	if data[3] != 0 {
		comRelease(data[3])
	}
	if uint32(hr) == mfNeedMoreInput {
		if data[1] != 0 && data[1] != ownSample {
			comRelease(data[1])
		}
		if ownSample != 0 {
			comRelease(ownSample)
		}
		if ownBuffer != 0 {
			comRelease(ownBuffer)
		}
		return encode.Packet{}, false, nil
	}
	if int32(hr) < 0 {
		if ownSample != 0 {
			comRelease(ownSample)
		}
		if ownBuffer != 0 {
			comRelease(ownBuffer)
		}
		return encode.Packet{}, false, fmt.Errorf("screen: MF H.264 ProcessOutput failed (0x%08x)", uint32(hr))
	}
	sample := data[1]
	if sample == 0 {
		sample = ownSample
	}
	if sample == 0 {
		return encode.Packet{}, false, nil
	}
	payload, pts, err := mfSampleData(sample)
	if sample != 0 && sample != ownSample {
		comRelease(sample)
	}
	if ownSample != 0 {
		comRelease(ownSample)
	}
	if ownBuffer != 0 {
		comRelease(ownBuffer)
	}
	if err != nil {
		return encode.Packet{}, false, err
	}
	e.annex = h264AnnexB(e.annex[:0], payload)
	if len(e.annex) == 0 {
		return encode.Packet{}, false, nil
	}
	packet := encode.Packet{
		Data:     e.annex,
		Keyframe: h264HasIDR(e.annex),
		PTS:      pts / 10,
	}
	return packet, true, nil
}

func (e *mfH264Encoder) SetBitrate(kbps int) error {
	if kbps <= 0 {
		return nil
	}
	e.bitrate = kbps
	if e.codec != 0 {
		return mfSetCodecU32(e.codec, &mfCodecMeanBitrate, uint32(kbps*1000))
	}
	return nil
}

func (e *mfH264Encoder) Close() error {
	if e.mft != 0 {
		comCall(e.mft, mftProcessMessage, mftMessageFlush, 0)
		comRelease(e.mft)
		e.mft = 0
	}
	if e.codec != 0 {
		comRelease(e.codec)
		e.codec = 0
	}
	if e.read != nil {
		e.read.Close()
		e.read = nil
	}
	if e.ctx != 0 {
		comRelease(e.ctx)
		e.ctx = 0
	}
	return nil
}

func mfStartup() error {
	mfStartOnce.Do(func() {
		_ = windows.CoInitializeEx(0, coinitMultithreaded)
		if err := procMFStartup.Find(); err != nil {
			mfStartErr = err
			return
		}
		if hr, _, _ := procMFStartup.Call(mfVersion, mfStartupLite); int32(hr) < 0 {
			mfStartErr = errors.New("screen: MFStartup failed")
		}
	})
	return mfStartErr
}

func mfMediaType(width, height, fps, bitrate int, subtype *windows.GUID) (uintptr, error) {
	var mt uintptr
	if hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); int32(hr) < 0 || mt == 0 {
		return 0, errors.New("screen: MFCreateMediaType failed")
	}
	_ = mfSetGUID(mt, &mfMTMajorType, &mfMediaTypeVideo)
	_ = mfSetGUID(mt, &mfMTSubtype, subtype)
	_ = mfSetU64(mt, &mfMTFrameSize, uint64(uint32(width))<<32|uint64(uint32(height)))
	_ = mfSetU64(mt, &mfMTFrameRate, uint64(uint32(fps))<<32|1)
	_ = mfSetU64(mt, &mfMTPixelAspect, uint64(1)<<32|1)
	_ = mfSetU32(mt, &mfMTInterlaceMode, interlaceProgressive)
	if bitrate > 0 {
		_ = mfSetU32(mt, &mfMTAvgBitrate, uint32(bitrate*1000))
	}
	return mt, nil
}

func mfSample(data []byte, pts, duration int64) (uintptr, uintptr, error) {
	buffer, err := mfMemoryBuffer(uint32(len(data)))
	if err != nil {
		return 0, 0, err
	}
	var locked uintptr
	if hr := comCall(buffer, mediaBufferLock, uintptr(unsafe.Pointer(&locked)), 0, 0); int32(hr) < 0 || locked == 0 {
		comRelease(buffer)
		return 0, 0, errors.New("screen: lock MF input buffer")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(locked)), len(data)), data)
	comCall(buffer, mediaBufferUnlock, 0, 0)
	comCall(buffer, mediaBufferSetCurrentSize, uintptr(len(data)), 0, 0)
	sample, err := mfCreateSample()
	if err != nil {
		comRelease(buffer)
		return 0, 0, err
	}
	comCall(sample, sampleAddBuffer, buffer, 0)
	comCall(sample, sampleSetSampleTime, uintptr(pts), 0)
	comCall(sample, sampleSetSampleDuration, uintptr(duration), 0)
	return sample, buffer, nil
}

func mfMemoryBuffer(size uint32) (uintptr, error) {
	var buffer uintptr
	if hr, _, _ := procMFCreateMemoryBuffer.Call(uintptr(size), uintptr(unsafe.Pointer(&buffer))); int32(hr) < 0 || buffer == 0 {
		return 0, errors.New("screen: MFCreateMemoryBuffer failed")
	}
	return buffer, nil
}

func mfCreateSample() (uintptr, error) {
	var sample uintptr
	if hr, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&sample))); int32(hr) < 0 || sample == 0 {
		return 0, errors.New("screen: MFCreateSample failed")
	}
	return sample, nil
}

func mfSampleData(sample uintptr) ([]byte, int64, error) {
	var buffer uintptr
	if hr := comCall(sample, sampleGetBufferByIndex, 0, uintptr(unsafe.Pointer(&buffer)), 0); int32(hr) < 0 || buffer == 0 {
		return nil, 0, errors.New("screen: MF output buffer missing")
	}
	defer comRelease(buffer)
	var locked uintptr
	if hr := comCall(buffer, mediaBufferLock, uintptr(unsafe.Pointer(&locked)), 0, 0); int32(hr) < 0 || locked == 0 {
		return nil, 0, errors.New("screen: lock MF output buffer")
	}
	defer comCall(buffer, mediaBufferUnlock, 0, 0)
	var length uint32
	comCall(buffer, mediaBufferCurrentLength, uintptr(unsafe.Pointer(&length)), 0)
	var pts int64
	comCall(sample, sampleGetSampleTime, uintptr(unsafe.Pointer(&pts)), 0)
	if length == 0 {
		return nil, pts, nil
	}
	out := make([]byte, length)
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(locked)), int(length)))
	return out, pts, nil
}

func mfSetGUID(obj uintptr, key, value *windows.GUID) error {
	if hr := comCall(obj, attrSetGUID, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(value)), 0); int32(hr) < 0 {
		return errors.New("screen: MF set GUID failed")
	}
	return nil
}

func mfSetU32(obj uintptr, key *windows.GUID, value uint32) error {
	if obj == 0 {
		return nil
	}
	if hr := comCall(obj, attrSetUINT32, uintptr(unsafe.Pointer(key)), uintptr(value), 0); int32(hr) < 0 {
		return errors.New("screen: MF set UINT32 failed")
	}
	return nil
}

func mfSetU64(obj uintptr, key *windows.GUID, value uint64) error {
	if hr := comCall(obj, attrSetUINT64, uintptr(unsafe.Pointer(key)), uintptr(value), 0); int32(hr) < 0 {
		return errors.New("screen: MF set UINT64 failed")
	}
	return nil
}

func mfSetCodecU32(codec uintptr, key *windows.GUID, value uint32) error {
	if codec == 0 {
		return nil
	}
	var variant [24]byte
	*(*uint16)(unsafe.Pointer(&variant[0])) = variantTypeUINT32
	*(*uint32)(unsafe.Pointer(&variant[8])) = value
	if hr := comCall(codec, codecAPIForceKeyFrame, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&variant[0]))); int32(hr) < 0 {
		return errors.New("screen: ICodecAPI SetValue failed")
	}
	return nil
}

func mfQueryInterface(obj uintptr, iid *windows.GUID) (uintptr, error) {
	var out uintptr
	if hr := comCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)), 0); int32(hr) < 0 || out == 0 {
		return 0, errors.New("screen: QueryInterface failed")
	}
	return out, nil
}

func mfGUID(d1 uint32, d2, d3 uint16, rest ...byte) windows.GUID {
	var g windows.GUID
	g.Data1, g.Data2, g.Data3 = d1, d2, d3
	copy(g.Data4[:], rest)
	return g
}

func mfVideoFormat(fourcc uint32) windows.GUID {
	return mfGUID(fourcc, 0x0000, 0x0010, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71)
}

func bgraToNV12(src []byte, width, height int, dst []byte) []byte {
	width &^= 1
	height &^= 1
	ySize := width * height
	need := ySize + ySize/2
	if cap(dst) < need {
		dst = make([]byte, need)
	}
	dst = dst[:need]
	clamp := func(v int) byte {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return byte(v)
	}
	for y := 0; y < height; y += 2 {
		for x := 0; x < width; x += 2 {
			var ys [4]byte
			uSum, vSum := 0, 0
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					i := ((y+dy)*width + x + dx) * 4
					b := int(src[i])
					g := int(src[i+1])
					r := int(src[i+2])
					ys[dy*2+dx] = clamp(((66*r + 129*g + 25*b + 128) >> 8) + 16)
					uSum += -38*r - 74*g + 112*b
					vSum += 112*r - 94*g - 18*b
				}
			}
			row := dst[y*width+x : (y+1)*width+x]
			row[0] = ys[0]
			row[1] = ys[1]
			next := dst[(y+1)*width+x : (y+2)*width+x]
			next[0] = ys[2]
			next[1] = ys[3]
			uv := ySize + (y/2)*width + x
			dst[uv] = clamp(((uSum/4 + 128) >> 8) + 128)
			dst[uv+1] = clamp(((vSum/4 + 128) >> 8) + 128)
		}
	}
	return dst
}

func h264AnnexB(dst, src []byte) []byte {
	if len(src) == 0 {
		return dst
	}
	if bytes.HasPrefix(src, []byte{0, 0, 0, 1}) || bytes.HasPrefix(src, []byte{0, 0, 1}) {
		return append(dst, src...)
	}
	for off := 0; off+4 <= len(src); {
		n := int(binary.BigEndian.Uint32(src[off:]))
		off += 4
		if n <= 0 || off+n > len(src) {
			return append(dst, src...)
		}
		dst = append(dst, 0, 0, 0, 1)
		dst = append(dst, src[off:off+n]...)
		off += n
	}
	return dst
}

func h264HasIDR(data []byte) bool {
	for i := 0; i+3 < len(data); i++ {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			if data[i+3]&0x1f == 5 {
				return true
			}
			i += 2
		}
	}
	return false
}

var _ encode.Encoder = (*mfH264Encoder)(nil)
