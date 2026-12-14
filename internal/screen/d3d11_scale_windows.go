//go:build windows

package screen

import (
	"syscall"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"
)

var (
	modD3DCompiler = syscall.NewLazyDLL("d3dcompiler_47.dll")
	procD3DCompile = modD3DCompiler.NewProc("D3DCompile")
)

const (
	dxgiFormatR10G10B10A2 = 24
	dxgiFormatB8G8R8A8    = 87

	d3d11BindConstantBuffer  = 0x4
	d3d11BindShaderResource  = 0x8
	d3d11BindRenderTarget    = 0x20
	d3d11BindUnorderedAccess = 0x80
	d3d11FormatTypedUAV      = 0x400000
	d3d11ViewDimTexture2D    = 4

	d3dCompileOpt3 = 1 << 15

	slotDevCreateBuffer              = 3
	slotDevCreateTexture2D           = 5
	slotDevCreateShaderResourceView  = 7
	slotDevCreateUnorderedAccessView = 8
	slotDevCreateComputeShader       = 18
	slotDevCheckFormatSupport        = 29
	slotDevImmediateContext          = 40

	slotCtxDispatch                  = 41
	slotCtxUpdateSubresource         = 48
	slotCtxCSSetShaderResources      = 67
	slotCtxCSSetUnorderedAccessViews = 68
	slotCtxCSSetShader               = 69
	slotCtxCSSetConstantBuffers      = 71

	slotBlobBufferPtr  = 3
	slotBlobBufferSize = 4
)

// Bilinear 4-tap GPU downscale compute shader for BGRA8/RGB10A2 desktop textures.
const scaleHLSL = `
cbuffer ScaleParams : register(b0) {
	uint srcW;
	uint srcH;
	uint dstW;
	uint dstH;
};
Texture2D<float4> srcTex : register(t0);
RWTexture2D<unorm float4> dstTex : register(u0);

[numthreads(8, 8, 1)]
void main(uint3 id : SV_DispatchThreadID) {
	if (id.x >= dstW || id.y >= dstH) {
		return;
	}
	float fx = ((float(id.x) + 0.5) * float(srcW) / float(dstW)) - 0.5;
	float fy = ((float(id.y) + 0.5) * float(srcH) / float(dstH)) - 0.5;
	fx = clamp(fx, 0.0, float(srcW - 1));
	fy = clamp(fy, 0.0, float(srcH - 1));
	int x0 = int(floor(fx));
	int y0 = int(floor(fy));
	int x1 = min(x0 + 1, int(srcW - 1));
	int y1 = min(y0 + 1, int(srcH - 1));
	float tx = fx - float(x0);
	float ty = fy - float(y0);
	float4 c00 = srcTex.Load(int3(x0, y0, 0));
	float4 c10 = srcTex.Load(int3(x1, y0, 0));
	float4 c01 = srcTex.Load(int3(x0, y1, 0));
	float4 c11 = srcTex.Load(int3(x1, y1, 0));
	float4 top = lerp(c00, c10, tx);
	float4 bot = lerp(c01, c11, tx);
	dstTex[id.xy] = lerp(top, bot, ty);
}
`

type d3d11BufferDesc struct {
	ByteWidth, Usage, BindFlags, CPUAccessFlags, MiscFlags, StructureByteStride uint32
}

type d3d11ViewDesc struct {
	Format, ViewDimension uint32
	U                     [4]uint32
}

type d3d11ScaleParams struct {
	SrcW, SrcH, DstW, DstH uint32
}

type d3d11FrameScaler struct {
	dev     uintptr
	ctx     uintptr
	shader  uintptr
	cb      uintptr
	params  *d3d11ScaleParams
	written d3d11ScaleParams

	dstTex uintptr
	dstUAV uintptr
	dstW   uint32
	dstH   uint32
	dstFmt uint32

	srvs      map[uintptr]uintptr
	bindSRV   [1]uintptr
	bindUAV   [1]uintptr
	bindCB    [1]uintptr
	nullSRV   [1]uintptr
	nullUAV   [1]uintptr
	uavCounts [1]uint32
	failed    bool
}

func newFrameScaler(src *display.Source) frameScaler {
	if src == nil || src.Device.Handle == 0 {
		return nil
	}
	if err := procD3DCompile.Find(); err != nil {
		return nil
	}
	var ctx uintptr
	comCall(src.Device.Handle, slotDevImmediateContext, uintptr(unsafe.Pointer(&ctx)))
	if ctx == 0 {
		return nil
	}
	return &d3d11FrameScaler{
		dev:    src.Device.Handle,
		ctx:    ctx,
		params: new(d3d11ScaleParams),
		srvs:   make(map[uintptr]uintptr),
	}
}

func compileScaleShader() ([]byte, bool) {
	srcB := []byte(scaleHLSL)
	nameB := []byte("portrait_scale.hlsl\x00")
	entryB := []byte("main\x00")
	targetB := []byte("cs_5_0\x00")
	var code, errs uintptr
	r, _, _ := procD3DCompile.Call(
		uintptr(unsafe.Pointer(&srcB[0])), uintptr(len(srcB)),
		uintptr(unsafe.Pointer(&nameB[0])), 0, 0,
		uintptr(unsafe.Pointer(&entryB[0])), uintptr(unsafe.Pointer(&targetB[0])),
		d3dCompileOpt3, 0,
		uintptr(unsafe.Pointer(&code)), uintptr(unsafe.Pointer(&errs)),
	)
	if errs != 0 {
		comRelease(errs)
	}
	if int32(r) < 0 || code == 0 {
		if code != 0 {
			comRelease(code)
		}
		return nil, false
	}
	defer comRelease(code)
	ptr := comCall(code, slotBlobBufferPtr)
	size := comCall(code, slotBlobBufferSize)
	if ptr == 0 || size == 0 {
		return nil, false
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), size))
	return out, true
}

func (s *d3d11FrameScaler) ensurePipeline() bool {
	if s.failed {
		return false
	}
	if s.shader != 0 && s.cb != 0 {
		return true
	}
	bytecode, ok := compileScaleShader()
	if !ok {
		s.failed = true
		return false
	}
	var cs uintptr
	hr := comCall(s.dev, slotDevCreateComputeShader, uintptr(unsafe.Pointer(&bytecode[0])), uintptr(len(bytecode)), 0, uintptr(unsafe.Pointer(&cs)))
	if int32(hr) < 0 || cs == 0 {
		s.failed = true
		return false
	}
	cbDesc := d3d11BufferDesc{ByteWidth: 16, BindFlags: d3d11BindConstantBuffer}
	var cb uintptr
	hr = comCall(s.dev, slotDevCreateBuffer, uintptr(unsafe.Pointer(&cbDesc)), 0, uintptr(unsafe.Pointer(&cb)))
	if int32(hr) < 0 || cb == 0 {
		comRelease(cs)
		s.failed = true
		return false
	}
	s.shader, s.cb = cs, cb
	s.bindCB[0] = cb
	return true
}

func (s *d3d11FrameScaler) Scale(frame capture.Frame, dstW, dstH int) (capture.Frame, bool) {
	if s == nil || s.failed || frame.Surface == 0 || dstW < 2 || dstH < 2 {
		return frame, false
	}
	if frame.Width == dstW && frame.Height == dstH {
		return frame, false
	}
	var srcDesc d3d11Texture2DDesc
	comCall(frame.Surface, 10, uintptr(unsafe.Pointer(&srcDesc)))
	if srcDesc.BindFlags&d3d11BindShaderResource == 0 || (srcDesc.Format != dxgiFormatB8G8R8A8 && srcDesc.Format != dxgiFormatR10G10B10A2) {
		return frame, false
	}
	var fmtSupport uint32
	if int32(comCall(s.dev, slotDevCheckFormatSupport, uintptr(srcDesc.Format), uintptr(unsafe.Pointer(&fmtSupport)))) < 0 || fmtSupport&d3d11FormatTypedUAV == 0 {
		s.failed = true
		return frame, false
	}
	if !s.ensurePipeline() {
		return frame, false
	}
	uw, uh := uint32(dstW), uint32(dstH)
	if s.dstTex == 0 || s.dstW != uw || s.dstH != uh || s.dstFmt != srcDesc.Format {
		if s.dstUAV != 0 {
			comRelease(s.dstUAV)
			s.dstUAV = 0
		}
		if s.dstTex != 0 {
			comRelease(s.dstTex)
			s.dstTex = 0
		}
		desc := d3d11Texture2DDesc{
			Width:       uw,
			Height:      uh,
			MipLevels:   1,
			ArraySize:   1,
			Format:      srcDesc.Format,
			SampleCount: 1,
			BindFlags:   d3d11BindShaderResource | d3d11BindUnorderedAccess | d3d11BindRenderTarget,
		}
		var tex uintptr
		if int32(comCall(s.dev, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&tex)))) < 0 || tex == 0 {
			s.failed = true
			return frame, false
		}
		uavDesc := d3d11ViewDesc{Format: srcDesc.Format, ViewDimension: d3d11ViewDimTexture2D}
		var uav uintptr
		if int32(comCall(s.dev, slotDevCreateUnorderedAccessView, tex, uintptr(unsafe.Pointer(&uavDesc)), uintptr(unsafe.Pointer(&uav)))) < 0 || uav == 0 {
			comRelease(tex)
			s.failed = true
			return frame, false
		}
		s.dstTex, s.dstUAV, s.dstW, s.dstH, s.dstFmt = tex, uav, uw, uh, srcDesc.Format
		s.bindUAV[0] = uav
	}
	srv, ok := s.srvs[frame.Surface]
	if !ok {
		if len(s.srvs) >= 4 {
			for k, v := range s.srvs {
				comRelease(v)
				delete(s.srvs, k)
			}
		}
		srvDesc := d3d11ViewDesc{Format: srcDesc.Format, ViewDimension: d3d11ViewDimTexture2D, U: [4]uint32{0, 1}}
		if int32(comCall(s.dev, slotDevCreateShaderResourceView, frame.Surface, uintptr(unsafe.Pointer(&srvDesc)), uintptr(unsafe.Pointer(&srv)))) < 0 || srv == 0 {
			return frame, false
		}
		s.srvs[frame.Surface] = srv
	}
	want := d3d11ScaleParams{SrcW: uint32(frame.Width), SrcH: uint32(frame.Height), DstW: uw, DstH: uh}
	if want != s.written {
		*s.params = want
		comCall(s.ctx, slotCtxUpdateSubresource, s.cb, 0, 0, uintptr(unsafe.Pointer(s.params)), 0, 0)
		s.written = want
	}
	s.bindSRV[0] = srv
	comCall(s.ctx, slotCtxCSSetShader, s.shader, 0, 0)
	comCall(s.ctx, slotCtxCSSetConstantBuffers, 0, 1, uintptr(unsafe.Pointer(&s.bindCB[0])))
	comCall(s.ctx, slotCtxCSSetShaderResources, 0, 1, uintptr(unsafe.Pointer(&s.bindSRV[0])))
	comCall(s.ctx, slotCtxCSSetUnorderedAccessViews, 0, 1, uintptr(unsafe.Pointer(&s.bindUAV[0])), uintptr(unsafe.Pointer(&s.uavCounts[0])))
	comCall(s.ctx, slotCtxDispatch, uintptr((dstW+7)/8), uintptr((dstH+7)/8), 1)
	comCall(s.ctx, slotCtxCSSetShaderResources, 0, 1, uintptr(unsafe.Pointer(&s.nullSRV[0])))
	comCall(s.ctx, slotCtxCSSetUnorderedAccessViews, 0, 1, uintptr(unsafe.Pointer(&s.nullUAV[0])), uintptr(unsafe.Pointer(&s.uavCounts[0])))

	out := frame
	out.Surface = s.dstTex
	out.Width = dstW
	out.Height = dstH
	out.Dirty = nil
	return out, true
}

func (s *d3d11FrameScaler) Close() {
	if s == nil {
		return
	}
	for k, v := range s.srvs {
		comRelease(v)
		delete(s.srvs, k)
	}
	if s.dstUAV != 0 {
		comRelease(s.dstUAV)
		s.dstUAV = 0
	}
	if s.dstTex != 0 {
		comRelease(s.dstTex)
		s.dstTex = 0
	}
	if s.cb != 0 {
		comRelease(s.cb)
		s.cb = 0
	}
	if s.shader != 0 {
		comRelease(s.shader)
		s.shader = 0
	}
	if s.ctx != 0 {
		comRelease(s.ctx)
		s.ctx = 0
	}
}
