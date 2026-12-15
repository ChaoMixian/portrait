//go:build (linux && !android && (amd64 || arm64)) && !android && !ios

package screen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/codec/hevc"
	"github.com/planckdotgg/planck/pkg/encode"
	"github.com/planckdotgg/planck/pkg/gpu"
)

// libva 2.20 constants and LP64 struct offsets for VA-API HEVC VBR encoding
// with hardware VPP scaling. Unlike CBR with a 1-frame HRD buffer, VBR gives
// IDR keyframes ample bits for crisp desktop text while shrinking static
// P-frames to a few hundred bytes.
const (
	vaStatusSuccess = 0

	vaProfileNone          = ^uintptr(0)
	vaProfileHEVCMain      = 17
	vaProfileHEVCMain10    = 18
	vaEntrypointEncSlice   = 6
	vaEntrypointEncSliceLP = 8
	vaEntrypointVideoProc  = 10

	vaConfigAttribRTFormat            = 0
	vaConfigAttribRateControl         = 5
	vaConfigAttribEncPackedHeaders    = 10
	vaConfigAttribEncMaxSlices        = 14
	vaConfigAttribPredictionDirection = 39
	vaConfigAttribEncHEVCFeatures     = 50
	vaConfigAttribEncHEVCBlockSizes   = 51
	vaAttribNotSupported              = 0x80000000

	vaRTFormatYUV420    = 0x1
	vaRTFormatYUV420_10 = 0x100
	vaRTFormatRGB32     = 0x20000

	vaRCCBR = 2
	vaRCVBR = 4

	vaPackedHeaderSequence = 1
	vaPackedHeaderSlice    = 4
	vaPackedTypeSequence   = 1
	vaPackedTypeSlice      = 3

	vaPredictionBiNotEmpty = 4

	vaEncCodedBufferType                 = 21
	vaEncSequenceParameterBufferType     = 22
	vaEncPictureParameterBufferType      = 23
	vaEncSliceParameterBufferType        = 24
	vaEncPackedHeaderParameterBufferType = 25
	vaEncPackedHeaderDataBufferType      = 26
	vaEncMiscParameterBufferType         = 27
	vaProcPipelineParameterBufferType    = 41

	vaMiscFrameRate   = 0
	vaMiscRateControl = 1
	vaMiscHRD         = 5

	vaSurfaceAttribPixelFormat = 1
	vaSurfaceAttribMemoryType  = 6
	vaSurfaceAttribExternalBuf = 7
	vaSurfaceAttribSettable    = 2
	vaGenericValueInteger      = 1
	vaGenericValuePointer      = 3
	vaMemTypeDRMPrime2         = 0x40000000

	vaProgressive        = 1
	vaPictureHEVCInvalid = 0x1
	vaInvalidID          = 0xffffffff

	vaProcColorStandardBT709 = 2
	vaSourceRangeReduced     = 1
	vaSourceRangeFull        = 2

	vaFourccNV12 = 0x3231564E
	vaFourccP010 = 0x30313050
	vaFourccBGRX = 0x58524742
	vaFourccBGRA = 0x41524742
	vaFourccRGBX = 0x58424752
	vaFourccRGBA = 0x41424752

	vaSizePictureHEVC = 28

	vaSizeSeq     = 116
	vaSeqProfile  = 0
	vaSeqLevel    = 1
	vaSeqIntra    = 4
	vaSeqIntraIDR = 8
	vaSeqIPPeriod = 12
	vaSeqBitrate  = 16
	vaSeqWidth    = 20
	vaSeqHeight   = 22
	vaSeqFields   = 24
	vaSeqMinCb    = 28
	vaSeqDiffCb   = 29
	vaSeqMinTb    = 30
	vaSeqDiffTb   = 31
	vaSeqTHInter  = 32
	vaSeqTHIntra  = 33

	vaSizePic      = 576
	vaPicCurr      = 0
	vaPicRefs      = 28
	vaPicCodedBuf  = 448
	vaPicColocated = 452
	vaPicInitQP    = 454
	vaPicL0Default = 502
	vaPicNalType   = 505
	vaPicFields    = 508

	vaSizeSlice      = 1076
	vaSliceAddress   = 0
	vaSliceNumCtu    = 4
	vaSliceType      = 8
	vaSliceList0     = 12
	vaSliceList1     = 432
	vaSliceMergeCand = 1034
	vaSliceFields    = 1040

	vaSizeMiscRC        = 60
	vaRCBitrate         = 0
	vaRCTargetPercent   = 4
	vaRCWindow          = 8
	vaRCInitialQP       = 12
	vaRCMinQP           = 16
	vaRCFlags           = 24
	vaRCMaxQP           = 32
	vaRCFlagReset       = 1
	vaRCFlagNoFrameSkip = 2
	vaRCFlagNoStuffing  = 4
	vaSizeMiscFrameRate = 24
	vaSizeMiscHRD       = 24
	vaHRDFullness       = 0
	vaHRDSize           = 4

	vaSizePackedParam = 28
	vaPackedType      = 0
	vaPackedBits      = 4
	vaPackedEmulation = 8

	vaSegSize = 0
	vaSegBuf  = 16
	vaSegNext = 24

	vaSizePipeline      = 224
	vaPPSurface         = 0
	vaPPSurfaceRegion   = 8
	vaPPSurfaceStandard = 16
	vaPPOutputRegion    = 24
	vaPPBackground      = 32
	vaPPOutputStandard  = 36
	vaPPInputProps      = 132
	vaPPOutputProps     = 140
	vaColorPropsRange   = 1

	vaFeatAMP         = 4
	vaFeatSAO         = 6
	vaFeatTemporalMVP = 10
	vaFeatStrongIntra = 12
	vaFeatSignHiding  = 16
	vaFeatCIP         = 18
	vaFeatTSkip       = 20
	vaFeatCuQPDelta   = 22
	vaFeatRequired    = 2
)

var vaLib struct {
	once sync.Once
	err  error

	getDisplayDRM, initialize, terminate, queryVendor, errorStr, setInfoCallback uintptr
	maxEntrypoints, queryEntrypoints, getConfigAttributes                        uintptr
	createConfig, destroyConfig, createSurfaces, destroySurfaces                 uintptr
	createContext, destroyContext, createBuffer, destroyBuffer                   uintptr
	beginPicture, renderPicture, endPicture, syncSurface                         uintptr
	deriveImage, destroyImage, mapBuffer, unmapBuffer                            uintptr
}

func loadVALib() error {
	vaLib.once.Do(func() {
		va, err := purego.Dlopen("libva.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			vaLib.err = fmt.Errorf("%w: no libva (%v)", encode.ErrUnsupported, err)
			return
		}
		drm, err := purego.Dlopen("libva-drm.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			vaLib.err = fmt.Errorf("%w: no libva-drm (%v)", encode.ErrUnsupported, err)
			return
		}
		for _, sym := range []struct {
			h    uintptr
			p    *uintptr
			name string
		}{
			{drm, &vaLib.getDisplayDRM, "vaGetDisplayDRM"},
			{va, &vaLib.initialize, "vaInitialize"},
			{va, &vaLib.terminate, "vaTerminate"},
			{va, &vaLib.queryVendor, "vaQueryVendorString"},
			{va, &vaLib.errorStr, "vaErrorStr"},
			{va, &vaLib.maxEntrypoints, "vaMaxNumEntrypoints"},
			{va, &vaLib.queryEntrypoints, "vaQueryConfigEntrypoints"},
			{va, &vaLib.getConfigAttributes, "vaGetConfigAttributes"},
			{va, &vaLib.createConfig, "vaCreateConfig"},
			{va, &vaLib.destroyConfig, "vaDestroyConfig"},
			{va, &vaLib.createSurfaces, "vaCreateSurfaces"},
			{va, &vaLib.destroySurfaces, "vaDestroySurfaces"},
			{va, &vaLib.createContext, "vaCreateContext"},
			{va, &vaLib.destroyContext, "vaDestroyContext"},
			{va, &vaLib.createBuffer, "vaCreateBuffer"},
			{va, &vaLib.destroyBuffer, "vaDestroyBuffer"},
			{va, &vaLib.beginPicture, "vaBeginPicture"},
			{va, &vaLib.renderPicture, "vaRenderPicture"},
			{va, &vaLib.endPicture, "vaEndPicture"},
			{va, &vaLib.syncSurface, "vaSyncSurface"},
			{va, &vaLib.deriveImage, "vaDeriveImage"},
			{va, &vaLib.destroyImage, "vaDestroyImage"},
			{va, &vaLib.mapBuffer, "vaMapBuffer"},
			{va, &vaLib.unmapBuffer, "vaUnmapBuffer"},
		} {
			if *sym.p, err = purego.Dlsym(sym.h, sym.name); err != nil {
				vaLib.err = fmt.Errorf("%w: libva lacks %s", encode.ErrUnsupported, sym.name)
				return
			}
		}
		vaLib.setInfoCallback, _ = purego.Dlsym(va, "vaSetInfoCallback")
		if os.Getenv("LIBVA_DRIVER_NAME") == "" {
			if _, err := os.Stat("/dev/dxg"); err == nil {
				if matches, _ := filepath.Glob("/usr/lib/*/dri/d3d12_drv_video.so"); len(matches) > 0 {
					_ = os.Setenv("LIBVA_DRIVER_NAME", "d3d12")
				}
			}
		}
	})
	return vaLib.err
}

//go:uintptrescapes
func vaCall(fn uintptr, args ...uintptr) int32 {
	r, _, _ := purego.SyscallN(fn, args...)
	return int32(r)
}

func vaPtr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

func vaCString(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for *(*byte)(vaPtr(p + uintptr(n))) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(vaPtr(p)), n))
}

func vaStatus(what string, s int32) error {
	if s == vaStatusSuccess {
		return nil
	}
	r, _, _ := purego.SyscallN(vaLib.errorStr, uintptr(s))
	return fmt.Errorf("vaapi-vbr: %s: %s (%d)", what, vaCString(r), s)
}

func vaPut8(b []byte, off int, v uint8)   { b[off] = v }
func vaPut16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }
func vaPut32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }
func vaBit(n uint, on bool) uint32 {
	if on {
		return 1 << n
	}
	return 0
}

type vaRect struct {
	x, y int16
	w, h uint16
}

type vaImportKey struct {
	serial uint64
	fd     int32
}

type vaConfigAttrib struct{ typ, value uint32 }

type vaSurfaceAttrib struct {
	typ, flags uint32
	valueType  uint32
	_          uint32
	value      uint64
}

type vaDRMPrimeDescriptor struct {
	fourcc, width, height, numObjects uint32
	objects                           [4]struct {
		fd       int32
		size     uint32
		modifier uint64
	}
	numLayers uint32
	layers    [4]struct {
		drmFormat, numPlanes       uint32
		objectIndex, offset, pitch [4]uint32
	}
	_ uint32
}

type vaImageStruct struct {
	id                    uint32
	format                [12]uint32
	buf                   uint32
	width, height         uint16
	dataSize, numPlanes   uint32
	pitches, offsets      [3]uint32
	numPalette, entrySize int32
	componentOrder        [4]int8
	_                     [4]uint32
}

type vaDisplay struct {
	fd     int
	dpy    uintptr
	vendor string
	node   gpu.RenderNode
}

func openVADisplay(adapter gpu.Adapter) (*vaDisplay, error) {
	if err := loadVALib(); err != nil {
		return nil, err
	}
	nodes, err := gpu.RenderNodes()
	if err != nil || len(nodes) == 0 {
		return nil, fmt.Errorf("%w: no DRM render node", encode.ErrUnsupported)
	}
	for i, n := range nodes {
		if n.Adapter.LUID == adapter.LUID {
			nodes[0], nodes[i] = nodes[i], nodes[0]
			break
		}
	}
	var errs []error
	for _, n := range nodes {
		d, err := initVADisplay(n)
		if err == nil {
			return d, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", n.Path, err))
	}
	return nil, fmt.Errorf("%w: %v", encode.ErrUnsupported, errors.Join(errs...))
}

func initVADisplay(n gpu.RenderNode) (*vaDisplay, error) {
	fd, err := syscall.Open(n.Path, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	d := &vaDisplay{fd: fd, node: n}
	r, _, _ := purego.SyscallN(vaLib.getDisplayDRM, uintptr(fd))
	if d.dpy = r; d.dpy == 0 {
		_ = syscall.Close(fd)
		return nil, errors.New("vaGetDisplayDRM failed")
	}
	if vaLib.setInfoCallback != 0 {
		purego.SyscallN(vaLib.setInfoCallback, d.dpy, 0, 0)
	}
	var major, minor int32
	if err := vaStatus("vaInitialize", vaCall(vaLib.initialize, d.dpy, uintptr(unsafe.Pointer(&major)), uintptr(unsafe.Pointer(&minor)))); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	v, _, _ := purego.SyscallN(vaLib.queryVendor, d.dpy)
	d.vendor = vaCString(v)
	return d, nil
}

func (d *vaDisplay) close() {
	if d.dpy != 0 {
		vaCall(vaLib.terminate, d.dpy)
		d.dpy = 0
	}
	if d.fd > 0 {
		_ = syscall.Close(d.fd)
		d.fd = 0
	}
}

func (d *vaDisplay) entrypoints(profile uintptr) map[int32]bool {
	n := vaCall(vaLib.maxEntrypoints, d.dpy)
	if n <= 0 {
		return nil
	}
	list := make([]int32, n)
	var got int32
	if vaCall(vaLib.queryEntrypoints, d.dpy, profile, uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(&got))) != vaStatusSuccess {
		return nil
	}
	out := map[int32]bool{}
	for _, e := range list[:got] {
		out[e] = true
	}
	return out
}

func (d *vaDisplay) attribs(profile, entrypoint uintptr, types ...uint32) map[uint32]uint32 {
	list := make([]vaConfigAttrib, len(types))
	for i, typ := range types {
		list[i].typ = typ
	}
	out := map[uint32]uint32{}
	if vaCall(vaLib.getConfigAttributes, d.dpy, profile, entrypoint, uintptr(unsafe.Pointer(&list[0])), uintptr(len(list))) != vaStatusSuccess {
		for _, typ := range types {
			out[typ] = vaAttribNotSupported
		}
		return out
	}
	for _, a := range list {
		out[a.typ] = a.value
	}
	return out
}

func (d *vaDisplay) createConfig(profile, entrypoint uintptr, attribs []vaConfigAttrib) (uint32, error) {
	id := new(uint32)
	var p uintptr
	if len(attribs) > 0 {
		p = uintptr(unsafe.Pointer(&attribs[0]))
	}
	err := vaStatus("vaCreateConfig", vaCall(vaLib.createConfig, d.dpy, profile, entrypoint, p, uintptr(len(attribs)), uintptr(unsafe.Pointer(id))))
	return *id, err
}

func (d *vaDisplay) createSurfaces(rt, fourcc uint32, w, h, n int) ([]uint32, error) {
	ids := make([]uint32, n)
	attr := []vaSurfaceAttrib{{typ: vaSurfaceAttribPixelFormat, flags: vaSurfaceAttribSettable, valueType: vaGenericValueInteger, value: uint64(fourcc)}}
	err := vaStatus("vaCreateSurfaces", vaCall(vaLib.createSurfaces, d.dpy, uintptr(rt), uintptr(w), uintptr(h),
		uintptr(unsafe.Pointer(&ids[0])), uintptr(n), uintptr(unsafe.Pointer(&attr[0])), 1))
	return ids, err
}

func (d *vaDisplay) importSurface(rt uint32, desc *vaDRMPrimeDescriptor) (uint32, error) {
	id := new(uint32)
	attr := []vaSurfaceAttrib{
		{typ: vaSurfaceAttribMemoryType, flags: vaSurfaceAttribSettable, valueType: vaGenericValueInteger, value: vaMemTypeDRMPrime2},
		{typ: vaSurfaceAttribExternalBuf, flags: vaSurfaceAttribSettable, valueType: vaGenericValuePointer, value: uint64(uintptr(unsafe.Pointer(desc)))},
	}
	err := vaStatus("vaCreateSurfaces (DMA-BUF)", vaCall(vaLib.createSurfaces, d.dpy, uintptr(rt), uintptr(desc.width), uintptr(desc.height),
		uintptr(unsafe.Pointer(id)), 1, uintptr(unsafe.Pointer(&attr[0])), uintptr(len(attr))))
	return *id, err
}

func (d *vaDisplay) destroySurfaces(ids ...uint32) {
	if len(ids) > 0 {
		vaCall(vaLib.destroySurfaces, d.dpy, uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	}
}

func (d *vaDisplay) createContext(config uint32, w, h int, targets []uint32) (uint32, error) {
	id := new(uint32)
	var p uintptr
	if len(targets) > 0 {
		p = uintptr(unsafe.Pointer(&targets[0]))
	}
	err := vaStatus("vaCreateContext", vaCall(vaLib.createContext, d.dpy, uintptr(config), uintptr(w), uintptr(h), vaProgressive,
		p, uintptr(len(targets)), uintptr(unsafe.Pointer(id))))
	return *id, err
}

func (d *vaDisplay) buffer(ctx, typ uint32, data []byte) (uint32, error) {
	id := new(uint32)
	err := vaStatus("vaCreateBuffer", vaCall(vaLib.createBuffer, d.dpy, uintptr(ctx), uintptr(typ), uintptr(len(data)), 1,
		uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(id))))
	return *id, err
}

func (d *vaDisplay) upload(surface uint32, planes [4]unsafe.Pointer, pitches [4]uint32, rowBytes int, heights []int) error {
	img := new(vaImageStruct)
	if err := vaStatus("vaDeriveImage", vaCall(vaLib.deriveImage, d.dpy, uintptr(surface), uintptr(unsafe.Pointer(img)))); err != nil {
		return err
	}
	defer vaCall(vaLib.destroyImage, d.dpy, uintptr(img.id))
	base := new(uintptr)
	if err := vaStatus("vaMapBuffer", vaCall(vaLib.mapBuffer, d.dpy, uintptr(img.buf), uintptr(unsafe.Pointer(base)))); err != nil {
		return err
	}
	defer vaCall(vaLib.unmapBuffer, d.dpy, uintptr(img.buf))
	for p, rows := range heights {
		if p >= int(img.numPlanes) {
			break
		}
		for y := range rows {
			src := unsafe.Slice((*byte)(unsafe.Add(planes[p], y*int(pitches[p]))), rowBytes)
			dst := unsafe.Slice((*byte)(vaPtr(*base+uintptr(img.offsets[p])+uintptr(y)*uintptr(img.pitches[p]))), rowBytes)
			copy(dst, src)
		}
	}
	return nil
}

type vaapiVBREncoder struct {
	d       *vaDisplay
	adapter gpu.Adapter
	cfg     encode.Config
	caps    encode.Caps

	config, ctx uint32
	made        struct{ config, ctx, surfaces, coded, rgb bool }
	rcMode      uint32
	rt, fourcc  uint32
	w, h        int
	input       uint32
	recon       [2]uint32
	coded       uint32
	cur         int
	haveRef     bool
	poc         uint32
	frame       int64

	stream    hevc.Stream
	packed    bool
	lowDelayB bool
	ctbs      int
	slices    []uint32
	sendRC    bool
	paramSets []byte

	vpp, vppCtx  uint32
	haveVPP      bool
	rgb          uint32
	rgbFourcc    uint32
	rgbW, rgbH   int
	imports      map[vaImportKey]uint32
	inRect, outR vaRect

	seq, pic, slice, pipeline []byte
	bufs                      []uint32
}

func openVAAPIVBREncoder(adapter gpu.Adapter, cfg encode.Config) (encode.Encoder, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Codec != encode.HEVC || cfg.Chroma.Full() || cfg.SubFrame || cfg.HDR10 {
		return nil, fmt.Errorf("%w: vaapi-vbr supports 4:2:0 HEVC only", encode.ErrUnsupported)
	}
	if cfg.Source == capture.FormatRGB10A2 || cfg.Source == capture.FormatRGBA16F {
		return nil, fmt.Errorf("%w: %s input on vaapi-vbr", encode.ErrUnsupported, cfg.Source)
	}
	d, err := openVADisplay(adapter)
	if err != nil {
		return nil, err
	}
	e := &vaapiVBREncoder{
		d: d, adapter: adapter, cfg: cfg, imports: map[vaImportKey]uint32{},
		seq: make([]byte, vaSizeSeq), pic: make([]byte, vaSizePic),
		slice: make([]byte, vaSizeSlice), pipeline: make([]byte, vaSizePipeline),
	}
	if e.adapter.Name == "" {
		e.adapter.Name = d.vendor
	}
	if err := e.init(); err != nil {
		_ = e.Close()
		return nil, err
	}
	return e, nil
}

func (e *vaapiVBREncoder) init() error {
	cfg := e.cfg
	profile, rt, fourcc, depth := uintptr(vaProfileHEVCMain), uint32(vaRTFormatYUV420), uint32(vaFourccNV12), uint32(0)
	if cfg.Chroma.TenBit() {
		profile, rt, fourcc, depth = vaProfileHEVCMain10, vaRTFormatYUV420_10, vaFourccP010, 2
	}
	eps := e.d.entrypoints(profile)
	entry := uintptr(vaEntrypointEncSliceLP)
	if !eps[vaEntrypointEncSliceLP] {
		entry = vaEntrypointEncSlice
		if !eps[vaEntrypointEncSlice] {
			return fmt.Errorf("%w: HEVC encode unsupported on %s", encode.ErrUnsupported, e.adapter.Name)
		}
	}
	a := e.d.attribs(profile, entry, vaConfigAttribRTFormat, vaConfigAttribRateControl, vaConfigAttribEncPackedHeaders,
		vaConfigAttribEncMaxSlices, vaConfigAttribPredictionDirection, vaConfigAttribEncHEVCFeatures, vaConfigAttribEncHEVCBlockSizes)
	if a[vaConfigAttribRTFormat]&rt == 0 {
		return fmt.Errorf("%w: render target format %#x", encode.ErrUnsupported, rt)
	}
	rc := uint32(vaRCVBR)
	if a[vaConfigAttribRateControl]&vaRCVBR == 0 {
		if rc = vaRCCBR; a[vaConfigAttribRateControl]&vaRCCBR == 0 {
			return fmt.Errorf("%w: neither VBR nor CBR rate control", encode.ErrUnsupported)
		}
	}
	e.rcMode = rc
	attrs := []vaConfigAttrib{{vaConfigAttribRTFormat, rt}, {vaConfigAttribRateControl, rc}}
	if p := a[vaConfigAttribEncPackedHeaders]; p != vaAttribNotSupported {
		e.packed = p&(vaPackedHeaderSequence|vaPackedHeaderSlice) == vaPackedHeaderSequence|vaPackedHeaderSlice
		v := uint32(0)
		if e.packed {
			v = vaPackedHeaderSequence | vaPackedHeaderSlice
		}
		attrs = append(attrs, vaConfigAttrib{vaConfigAttribEncPackedHeaders, v})
	}
	if p := a[vaConfigAttribPredictionDirection]; p != vaAttribNotSupported {
		e.lowDelayB = p&vaPredictionBiNotEmpty != 0
	}
	var err error
	if e.config, err = e.d.createConfig(profile, entry, attrs); err != nil {
		return err
	}
	e.made.config = true
	e.rt, e.fourcc = rt, fourcc

	e.stream = vaStreamFor(cfg, depth, a[vaConfigAttribEncHEVCFeatures], a[vaConfigAttribEncHEVCBlockSizes])
	e.w, e.h = int(e.stream.Width), int(e.stream.Height)
	ctb := 1 << (e.stream.Log2MinCbMinus3 + 3 + e.stream.Log2DiffMaxMinCb)
	ctbW, ctbH := (e.w+ctb-1)/ctb, (e.h+ctb-1)/ctb
	e.ctbs = ctbW * ctbH
	n := max(cfg.Slices, 1)
	if m := a[vaConfigAttribEncMaxSlices]; m != vaAttribNotSupported && m > 0 {
		n = min(n, int(m))
	}
	n = min(n, ctbH)
	for i := range n {
		e.slices = append(e.slices, uint32(i*ctbH/n*ctbW))
	}
	e.slices = append(e.slices, uint32(e.ctbs))

	surfaces, err := e.d.createSurfaces(rt, fourcc, e.w, e.h, 3)
	if err != nil {
		return err
	}
	e.input, e.recon, e.made.surfaces = surfaces[0], [2]uint32{surfaces[1], surfaces[2]}, true
	if e.ctx, err = e.d.createContext(e.config, e.w, e.h, e.recon[:]); err != nil {
		return err
	}
	e.made.ctx = true
	coded := new(uint32)
	if err := vaStatus("vaCreateBuffer (coded)", vaCall(vaLib.createBuffer, e.d.dpy, uintptr(e.ctx), vaEncCodedBufferType,
		uintptr(max(e.w*e.h*3/2, 2<<20)), 1, 0, uintptr(unsafe.Pointer(coded)))); err != nil {
		return err
	}
	e.coded, e.made.coded = *coded, true
	e.caps = encode.Caps{
		Adapter:  e.adapter,
		Codecs:   []encode.Codec{encode.HEVC},
		Chroma:   map[encode.Codec][]encode.Chroma{encode.HEVC: {encode.NV12}},
		MaxWidth: 4096, MaxHeight: 4096, Engines: 1,
	}
	e.sendRC = true
	return nil
}

func vaStreamFor(cfg encode.Config, depth, features, blocks uint32) hevc.Stream {
	s := hevc.Stream{
		ProfileIdc: 1, LevelIdc: vaHEVCLevel(cfg.Width, cfg.Height, cfg.FPS), BitDepthMinus8: depth, Log2MaxPocLsb: 16,
		VisibleWidth: uint32(cfg.Width), VisibleHeight: uint32(cfg.Height), LoopFilterAcrossSlices: true,
		MaxDecPicBufferingMinus1: 1, InitQPMinus26: -4,
	}
	if depth > 0 {
		s.ProfileIdc = 2
	}
	minCb, ctb := uint32(4), uint32(5)
	s.Log2MinTbMinus2, s.Log2DiffMaxMinTb, s.MaxTHDepthInter, s.MaxTHDepthIntra = 0, 3, 3, 3
	if blocks != vaAttribNotSupported {
		ctb = blocks&3 + 3
		minCb = blocks>>4&3 + 3
		maxTb, minTb := blocks>>6&3+2, blocks>>8&3+2
		s.Log2MinTbMinus2, s.Log2DiffMaxMinTb = minTb-2, maxTb-minTb
		s.MaxTHDepthInter, s.MaxTHDepthIntra = blocks>>10&3, blocks>>14&3
	}
	s.Log2MinCbMinus3, s.Log2DiffMaxMinCb = minCb-3, ctb-minCb
	align := uint32(1) << minCb
	s.Width, s.Height = (s.VisibleWidth+align-1)&^(align-1), (s.VisibleHeight+align-1)&^(align-1)
	f := features
	if f == vaAttribNotSupported {
		f = 0
	}
	required := func(shift uint) bool { return f>>shift&3 == vaFeatRequired }
	s.AMP, s.SAO, s.TemporalMVP, s.StrongIntraSmoothing = required(vaFeatAMP), required(vaFeatSAO), required(vaFeatTemporalMVP), required(vaFeatStrongIntra)
	s.SignDataHiding, s.ConstrainedIntraPred, s.TransformSkip = required(vaFeatSignHiding), required(vaFeatCIP), required(vaFeatTSkip)
	s.CuQPDelta = features == vaAttribNotSupported || f>>vaFeatCuQPDelta&3 != 0
	return s
}

func vaHEVCLevel(w, h, fps int) uint32 {
	ps, sr := int64(w)*int64(h), int64(w)*int64(h)*int64(fps)
	for _, l := range []struct {
		idc    uint32
		ps, sr int64
	}{
		{93, 983040, 33177600}, {120, 2228224, 66846720}, {123, 2228224, 133693440},
		{150, 8912896, 267386880}, {153, 8912896, 534773760}, {156, 8912896, 1069547520},
		{180, 35651584, 1069547520}, {183, 35651584, 2139095040}, {186, 35651584, 4278190080},
	} {
		if ps <= l.ps && sr <= l.sr {
			return l.idc
		}
	}
	return 186
}

func (e *vaapiVBREncoder) Caps() encode.Caps { return e.caps }

func vaPutPicture(b []byte, off int, surface uint32, poc int32, flags uint32) {
	vaPut32(b, off, surface)
	vaPut32(b, off+4, uint32(poc))
	vaPut32(b, off+8, flags)
}

func vaClearPictures(b []byte, off, n int) {
	for i := range n {
		vaPutPicture(b, off+i*vaSizePictureHEVC, vaInvalidID, 0, vaPictureHEVCInvalid)
	}
}

func (e *vaapiVBREncoder) Encode(f capture.Frame, forceKey bool, dst []byte) (encode.Packet, error) {
	src, err := e.source(f)
	if err != nil {
		return encode.Packet{}, err
	}
	key := forceKey || !e.haveRef
	if key {
		e.poc = 0
	} else {
		e.poc++
	}
	if err := e.submit(src, key); err != nil {
		e.destroyBuffers()
		return encode.Packet{}, err
	}
	e.destroyBuffers()
	if err := vaStatus("vaSyncSurface", vaCall(vaLib.syncSurface, e.d.dpy, uintptr(src))); err != nil {
		return encode.Packet{}, err
	}
	out, err := e.readCoded(dst[:0])
	if err != nil {
		return encode.Packet{}, err
	}
	if key {
		out = e.withParameterSets(out)
	}
	e.cur, e.haveRef = 1-e.cur, true
	pkt := encode.Packet{Data: out, Keyframe: key, PTS: e.frame}
	e.frame++
	return pkt, nil
}

func (e *vaapiVBREncoder) add(typ uint32, data []byte) error {
	id, err := e.d.buffer(e.ctx, typ, data)
	if err != nil {
		return err
	}
	e.bufs = append(e.bufs, id)
	return nil
}

func (e *vaapiVBREncoder) destroyBuffers() {
	for _, b := range e.bufs {
		vaCall(vaLib.destroyBuffer, e.d.dpy, uintptr(b))
	}
	e.bufs = e.bufs[:0]
}

func vaMisc(typ uint32, size int) []byte {
	b := make([]byte, 4+size)
	vaPut32(b, 0, typ)
	return b
}

func (e *vaapiVBREncoder) submit(src uint32, key bool) error {
	cfg, s := e.cfg, &e.stream
	targetBitrate := uint32(cfg.BitrateKbps) * 1000
	maxBitrate := targetBitrate
	targetPercent := uint32(100)
	if e.rcMode == vaRCVBR {
		peak := int64(cfg.BitrateKbps) * 1500
		if peak > 60_000_000 {
			peak = 60_000_000
		}
		maxBitrate = uint32(peak)
		targetPercent = 67
	}
	if key {
		q := e.seq
		clear(q)
		vaPut8(q, vaSeqProfile, uint8(s.ProfileIdc))
		vaPut8(q, vaSeqLevel, uint8(s.LevelIdc))
		vaPut32(q, vaSeqIntra, uint32(cfg.FPS*10))
		vaPut32(q, vaSeqIntraIDR, uint32(cfg.FPS*10))
		vaPut32(q, vaSeqIPPeriod, 1)
		vaPut32(q, vaSeqBitrate, maxBitrate)
		vaPut16(q, vaSeqWidth, uint16(e.w))
		vaPut16(q, vaSeqHeight, uint16(e.h))
		fields := uint32(1) | s.BitDepthMinus8<<3 | s.BitDepthMinus8<<6 | 1<<16
		fields |= vaBit(10, s.StrongIntraSmoothing) | vaBit(11, s.AMP) | vaBit(12, s.SAO) | vaBit(15, s.TemporalMVP)
		vaPut32(q, vaSeqFields, fields)
		vaPut8(q, vaSeqMinCb, uint8(s.Log2MinCbMinus3))
		vaPut8(q, vaSeqDiffCb, uint8(s.Log2DiffMaxMinCb))
		vaPut8(q, vaSeqMinTb, uint8(s.Log2MinTbMinus2))
		vaPut8(q, vaSeqDiffTb, uint8(s.Log2DiffMaxMinTb))
		vaPut8(q, vaSeqTHInter, uint8(s.MaxTHDepthInter))
		vaPut8(q, vaSeqTHIntra, uint8(s.MaxTHDepthIntra))
		if err := e.add(vaEncSequenceParameterBufferType, q); err != nil {
			return err
		}
	}
	if key || e.sendRC {
		rc := vaMisc(vaMiscRateControl, vaSizeMiscRC)
		vaPut32(rc[4:], vaRCBitrate, maxBitrate)
		vaPut32(rc[4:], vaRCTargetPercent, targetPercent)
		vaPut32(rc[4:], vaRCWindow, 1000)
		vaPut32(rc[4:], vaRCInitialQP, 22)
		vaPut32(rc[4:], vaRCMinQP, 16)
		vaPut32(rc[4:], vaRCMaxQP, 36)
		flags := uint32(vaRCFlagNoFrameSkip | vaRCFlagNoStuffing)
		if e.sendRC && e.haveRef {
			flags |= vaRCFlagReset
		}
		vaPut32(rc[4:], vaRCFlags, flags)

		fr := vaMisc(vaMiscFrameRate, vaSizeMiscFrameRate)
		vaPut32(fr[4:], 0, uint32(cfg.FPS))

		hrd := vaMisc(vaMiscHRD, vaSizeMiscHRD)
		vaPut32(hrd[4:], vaHRDSize, maxBitrate)
		vaPut32(hrd[4:], vaHRDFullness, maxBitrate*3/4)
		for _, b := range [][]byte{rc, fr, hrd} {
			if err := e.add(vaEncMiscParameterBufferType, b); err != nil {
				return err
			}
		}
		e.sendRC = false
	}
	cur, ref := e.recon[e.cur], e.recon[1-e.cur]
	codingType, slice := uint32(1), hevc.SliceI
	if !key {
		codingType, slice = 2, hevc.SliceP
		if e.lowDelayB {
			codingType, slice = 3, hevc.SliceB
		}
	}
	p := e.pic
	clear(p)
	vaPutPicture(p, vaPicCurr, cur, int32(e.poc), 0)
	vaClearPictures(p, vaPicRefs, 15)
	if !key {
		vaPutPicture(p, vaPicRefs, ref, int32(e.poc-1), 0)
	}
	vaPut32(p, vaPicCodedBuf, e.coded)
	vaPut8(p, vaPicColocated, 0xff)
	if s.TemporalMVP && !key {
		vaPut8(p, vaPicColocated, 0)
	}
	vaPut8(p, vaPicInitQP, uint8(26+s.InitQPMinus26))
	vaPut8(p, vaPicL0Default, 0)
	nalType := uint8(1)
	if key {
		nalType = hevc.NalIDRWRADL
	}
	vaPut8(p, vaPicNalType, nalType)
	fields := vaBit(0, key) | codingType<<1 | 1<<4 | vaBit(6, s.SignDataHiding) | vaBit(7, s.ConstrainedIntraPred) |
		vaBit(8, s.TransformSkip) | vaBit(9, s.CuQPDelta) | vaBit(16, s.LoopFilterAcrossSlices)
	vaPut32(p, vaPicFields, fields)
	if err := e.add(vaEncPictureParameterBufferType, p); err != nil {
		return err
	}
	if e.packed && key {
		var ps []byte
		for _, n := range [][]byte{s.VPS(), s.SPS(), s.PPS()} {
			ps = append(append(ps, 0, 0, 0, 1), n...)
		}
		if err := e.addPacked(vaPackedTypeSequence, ps); err != nil {
			return err
		}
	}
	for i := 0; i < len(e.slices)-1; i++ {
		h := hevc.Slice{IDR: key, Type: slice, Address: e.slices[i], PocLsb: e.poc & 0xffff, SAOLuma: s.SAO, SAOChroma: s.SAO, TemporalMVP: s.TemporalMVP}
		if e.packed {
			if err := e.addPacked(vaPackedTypeSlice, append([]byte{0, 0, 0, 1}, s.SliceHeader(h)...)); err != nil {
				return err
			}
		}
		b := e.slice
		clear(b)
		vaPut32(b, vaSliceAddress, e.slices[i])
		vaPut32(b, vaSliceNumCtu, e.slices[i+1]-e.slices[i])
		vaPut8(b, vaSliceType, uint8(slice))
		vaClearPictures(b, vaSliceList0, 15)
		vaClearPictures(b, vaSliceList1, 15)
		if !key {
			vaPutPicture(b, vaSliceList0, ref, int32(e.poc-1), 0)
			if e.lowDelayB {
				vaPutPicture(b, vaSliceList1, ref, int32(e.poc-1), 0)
			}
		}
		vaPut8(b, vaSliceMergeCand, uint8(5-s.FiveMinusMaxMergeCand))
		sf := vaBit(0, i == len(e.slices)-2) | vaBit(4, s.TemporalMVP && !key) | vaBit(5, s.SAO) | vaBit(6, s.SAO) |
			vaBit(12, s.LoopFilterAcrossSlices) | vaBit(13, e.lowDelayB && !key)
		vaPut32(b, vaSliceFields, sf)
		if err := e.add(vaEncSliceParameterBufferType, b); err != nil {
			return err
		}
	}
	if err := vaStatus("vaBeginPicture", vaCall(vaLib.beginPicture, e.d.dpy, uintptr(e.ctx), uintptr(src))); err != nil {
		return err
	}
	if err := vaStatus("vaRenderPicture", vaCall(vaLib.renderPicture, e.d.dpy, uintptr(e.ctx), uintptr(unsafe.Pointer(&e.bufs[0])), uintptr(len(e.bufs)))); err != nil {
		vaCall(vaLib.endPicture, e.d.dpy, uintptr(e.ctx))
		return err
	}
	return vaStatus("vaEndPicture", vaCall(vaLib.endPicture, e.d.dpy, uintptr(e.ctx)))
}

func (e *vaapiVBREncoder) addPacked(typ uint32, data []byte) error {
	p := make([]byte, vaSizePackedParam)
	vaPut32(p, vaPackedType, typ)
	vaPut32(p, vaPackedBits, uint32(len(data)*8))
	vaPut8(p, vaPackedEmulation, 1)
	if err := e.add(vaEncPackedHeaderParameterBufferType, p); err != nil {
		return err
	}
	return e.add(vaEncPackedHeaderDataBufferType, data)
}

func (e *vaapiVBREncoder) readCoded(out []byte) ([]byte, error) {
	seg := new(uintptr)
	if err := vaStatus("vaMapBuffer (coded)", vaCall(vaLib.mapBuffer, e.d.dpy, uintptr(e.coded), uintptr(unsafe.Pointer(seg)))); err != nil {
		return nil, err
	}
	for s := *seg; s != 0; s = *(*uintptr)(vaPtr(s + vaSegNext)) {
		n := *(*uint32)(vaPtr(s + vaSegSize))
		if buf := *(*uintptr)(vaPtr(s + vaSegBuf)); n > 0 && buf != 0 {
			out = append(out, unsafe.Slice((*byte)(vaPtr(buf)), n)...)
		}
	}
	return out, vaStatus("vaUnmapBuffer (coded)", vaCall(vaLib.unmapBuffer, e.d.dpy, uintptr(e.coded)))
}

func (e *vaapiVBREncoder) withParameterSets(au []byte) []byte {
	var ps []byte
	for _, n := range hevc.NALUnits(au) {
		if t := hevc.NALType(n); t == hevc.NalVPS || t == hevc.NalSPS || t == hevc.NalPPS {
			ps = append(append(ps, 0, 0, 0, 1), n...)
		}
	}
	if len(ps) > 0 {
		e.paramSets = ps
		return au
	}
	if len(e.paramSets) == 0 {
		return au
	}
	return append(bytes.Clone(e.paramSets), au...)
}

func (e *vaapiVBREncoder) source(f capture.Frame) (uint32, error) {
	d := capture.DMABufOf(f.Surface)
	if d == nil {
		return 0, errors.New("vaapi-vbr: frame has no picture")
	}
	vaFourcc, rgb, err := vaFormatFromDRM(d.Fourcc)
	if err != nil {
		return 0, err
	}
	if !rgb && vaFourcc != e.fourcc {
		return 0, fmt.Errorf("%w: %#x frames into a %#x encoder", encode.ErrUnsupported, vaFourcc, e.fourcc)
	}
	if d.HasFDs() {
		in, err := e.importFrame(d, vaFourcc, rgb)
		if err != nil {
			return 0, err
		}
		return e.input, e.process(in, f.Width, f.Height, rgb)
	}
	if !d.HasCPU() {
		return 0, errors.New("vaapi-vbr: frame has neither memory nor DMA-BUF planes")
	}
	if !rgb && f.Width <= e.w && f.Height <= e.h && f.Width == e.cfg.Width && f.Height == e.cfg.Height {
		bpp := 1
		if vaFourcc == vaFourccP010 {
			bpp = 2
		}
		return e.input, e.d.upload(e.input, d.CPU, d.Pitches, f.Width*bpp, []int{f.Height, f.Height / 2})
	}
	if !e.made.rgb || e.rgbFourcc != vaFourcc || e.rgbW != f.Width || e.rgbH != f.Height {
		if e.made.rgb {
			e.d.destroySurfaces(e.rgb)
			e.made.rgb = false
		}
		rt := uint32(vaRTFormatRGB32)
		if !rgb {
			rt = e.rt
		}
		s, err := e.d.createSurfaces(rt, vaFourcc, f.Width, f.Height, 1)
		if err != nil {
			return 0, err
		}
		e.rgb, e.rgbFourcc, e.rgbW, e.rgbH, e.made.rgb = s[0], vaFourcc, f.Width, f.Height, true
	}
	if rgb {
		if err := e.d.upload(e.rgb, d.CPU, d.Pitches, f.Width*4, []int{f.Height}); err != nil {
			return 0, err
		}
	} else {
		bpp := 1
		if vaFourcc == vaFourccP010 {
			bpp = 2
		}
		if err := e.d.upload(e.rgb, d.CPU, d.Pitches, f.Width*bpp, []int{f.Height, f.Height / 2}); err != nil {
			return 0, err
		}
	}
	return e.input, e.process(e.rgb, f.Width, f.Height, rgb)
}

func vaFormatFromDRM(drm uint32) (fourcc uint32, rgb bool, err error) {
	switch drm {
	case capture.FourccXRGB8888:
		return vaFourccBGRX, true, nil
	case capture.FourccARGB8888:
		return vaFourccBGRA, true, nil
	case capture.FourccXBGR8888:
		return vaFourccRGBX, true, nil
	case capture.FourccABGR8888:
		return vaFourccRGBA, true, nil
	case capture.FourccNV12:
		return vaFourccNV12, false, nil
	case capture.FourccP010:
		return vaFourccP010, false, nil
	}
	return 0, false, fmt.Errorf("%w: DRM format %#x", encode.ErrUnsupported, drm)
}

func (e *vaapiVBREncoder) importFrame(d *capture.DMABuf, fourcc uint32, rgb bool) (uint32, error) {
	k := vaImportKey{d.Serial, d.FDs[0]}
	if s, ok := e.imports[k]; ok {
		return s, nil
	}
	if len(e.imports) >= 16 {
		for k, s := range e.imports {
			e.d.destroySurfaces(s)
			delete(e.imports, k)
		}
	}
	desc := &vaDRMPrimeDescriptor{fourcc: fourcc, width: uint32(d.Width), height: uint32(d.Height), numLayers: 1}
	desc.layers[0].drmFormat, desc.layers[0].numPlanes = d.Fourcc, uint32(d.Planes)
	for i := range d.Planes {
		obj := -1
		for j := range int(desc.numObjects) {
			if desc.objects[j].fd == d.FDs[i] {
				obj = j
			}
		}
		if obj < 0 {
			obj = int(desc.numObjects)
			size, _ := syscall.Seek(int(d.FDs[i]), 0, 2)
			desc.objects[obj].fd, desc.objects[obj].size, desc.objects[obj].modifier = d.FDs[i], uint32(size), d.Modifier
			desc.numObjects++
		}
		desc.layers[0].objectIndex[i], desc.layers[0].offset[i], desc.layers[0].pitch[i] = uint32(obj), d.Offsets[i], d.Pitches[i]
	}
	rt := e.rt
	if rgb {
		rt = vaRTFormatRGB32
	}
	s, err := e.d.importSurface(rt, desc)
	if err != nil {
		return 0, err
	}
	e.imports[k] = s
	return s, nil
}

func (e *vaapiVBREncoder) process(in uint32, w, h int, rgb bool) error {
	if !e.haveVPP {
		var err error
		if e.vpp, err = e.d.createConfig(vaProfileNone, vaEntrypointVideoProc, nil); err != nil {
			return fmt.Errorf("%w: no video processor to convert frames: %v", encode.ErrUnsupported, err)
		}
		if e.vppCtx, err = e.d.createContext(e.vpp, e.w, e.h, []uint32{e.input}); err != nil {
			vaCall(vaLib.destroyConfig, e.d.dpy, uintptr(e.vpp))
			return err
		}
		e.haveVPP = true
	}
	e.inRect = vaRect{w: uint16(w), h: uint16(h)}
	e.outR = vaRect{w: uint16(e.cfg.Width), h: uint16(e.cfg.Height)}
	p := e.pipeline
	clear(p)
	vaPut32(p, vaPPSurface, in)
	*(*uintptr)(unsafe.Pointer(&p[vaPPSurfaceRegion])) = uintptr(unsafe.Pointer(&e.inRect))
	vaPut32(p, vaPPSurfaceStandard, vaProcColorStandardBT709)
	*(*uintptr)(unsafe.Pointer(&p[vaPPOutputRegion])) = uintptr(unsafe.Pointer(&e.outR))
	vaPut32(p, vaPPBackground, 0xff000000)
	vaPut32(p, vaPPOutputStandard, vaProcColorStandardBT709)
	inRange := uint8(vaSourceRangeReduced)
	if rgb {
		inRange = vaSourceRangeFull
	}
	vaPut8(p, vaPPInputProps+vaColorPropsRange, inRange)
	vaPut8(p, vaPPOutputProps+vaColorPropsRange, vaSourceRangeReduced)
	id, err := e.d.buffer(e.vppCtx, vaProcPipelineParameterBufferType, p)
	if err != nil {
		return err
	}
	defer vaCall(vaLib.destroyBuffer, e.d.dpy, uintptr(id))
	if err := vaStatus("vaBeginPicture (VPP)", vaCall(vaLib.beginPicture, e.d.dpy, uintptr(e.vppCtx), uintptr(e.input))); err != nil {
		return err
	}
	ids := []uint32{id}
	if err := vaStatus("vaRenderPicture (VPP)", vaCall(vaLib.renderPicture, e.d.dpy, uintptr(e.vppCtx), uintptr(unsafe.Pointer(&ids[0])), 1)); err != nil {
		vaCall(vaLib.endPicture, e.d.dpy, uintptr(e.vppCtx))
		return err
	}
	return vaStatus("vaEndPicture (VPP)", vaCall(vaLib.endPicture, e.d.dpy, uintptr(e.vppCtx)))
}

func (e *vaapiVBREncoder) SetBitrate(kbps int) error {
	if kbps <= 0 {
		return fmt.Errorf("vaapi-vbr: bitrate %d must be positive", kbps)
	}
	e.cfg.BitrateKbps, e.sendRC = kbps, true
	return nil
}

func (e *vaapiVBREncoder) Close() error {
	if e.d == nil {
		return nil
	}
	e.destroyBuffers()
	for _, s := range e.imports {
		e.d.destroySurfaces(s)
	}
	if e.haveVPP {
		vaCall(vaLib.destroyContext, e.d.dpy, uintptr(e.vppCtx))
		vaCall(vaLib.destroyConfig, e.d.dpy, uintptr(e.vpp))
	}
	if e.made.coded {
		vaCall(vaLib.destroyBuffer, e.d.dpy, uintptr(e.coded))
	}
	if e.made.ctx {
		vaCall(vaLib.destroyContext, e.d.dpy, uintptr(e.ctx))
	}
	if e.made.surfaces {
		e.d.destroySurfaces(e.input, e.recon[0], e.recon[1])
	}
	if e.made.rgb {
		e.d.destroySurfaces(e.rgb)
	}
	if e.made.config {
		vaCall(vaLib.destroyConfig, e.d.dpy, uintptr(e.config))
	}
	e.d.close()
	e.d = nil
	return nil
}

var _ encode.Encoder = (*vaapiVBREncoder)(nil)
