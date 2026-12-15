//go:build windows

package screen

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
)

const (
	dxgiFormatUnknown = 0
	d3d11UsageStaging = 3
	d3d11CPURead      = 0x20000
	d3d11MapRead      = 1

	slotCtxCopyResource = 47
	slotCtxMap          = 14
	slotCtxUnmap        = 15
)

type d3d11MappedSubresource struct {
	Data       uintptr
	RowPitch   uint32
	DepthPitch uint32
}

// d3d11Readback copies a captured D3D11 texture into a CPU buffer. Capture
// surfaces are GPU-only, so a software encoder needs one staging copy first.
type d3d11Readback struct {
	dev uintptr
	ctx uintptr

	width  int
	height int
	format uint32
	tex    uintptr
	buf    []byte
}

func newD3D11Readback(dev, ctx uintptr) *d3d11Readback {
	return &d3d11Readback{dev: dev, ctx: ctx}
}

func (r *d3d11Readback) Read(frame capture.Frame) ([]byte, error) {
	if r == nil || r.dev == 0 || r.ctx == 0 || frame.Surface == 0 {
		return nil, errors.New("screen: no D3D11 texture to read")
	}
	fmtDXGI := dxgiFormatFor(frame.Format)
	if fmtDXGI == dxgiFormatUnknown {
		return nil, fmt.Errorf("screen: software encoder cannot read %s", frame.Format)
	}
	if err := r.ensure(frame.Width, frame.Height, fmtDXGI); err != nil {
		return nil, err
	}
	comCall(r.ctx, slotCtxCopyResource, r.tex, frame.Surface)
	var mapped d3d11MappedSubresource
	hr := comCall(r.ctx, slotCtxMap, r.tex, 0, d3d11MapRead, 0, uintptr(unsafe.Pointer(&mapped)))
	if int32(hr) < 0 || mapped.Data == 0 {
		return nil, errors.New("screen: map D3D11 staging texture")
	}
	defer comCall(r.ctx, slotCtxUnmap, r.tex, 0)

	rowBytes := frame.Width * 4
	need := rowBytes * frame.Height
	if cap(r.buf) < need {
		r.buf = make([]byte, need)
	}
	r.buf = r.buf[:need]
	src := unsafe.Slice((*byte)(unsafe.Pointer(mapped.Data)), int(mapped.RowPitch)*frame.Height)
	for y := 0; y < frame.Height; y++ {
		row := src[y*int(mapped.RowPitch) : y*int(mapped.RowPitch)+rowBytes]
		dst := r.buf[y*rowBytes : (y+1)*rowBytes]
		if fmtDXGI == dxgiFormatB8G8R8A8 {
			copy(dst, row)
			continue
		}
		for x := 0; x < frame.Width; x++ {
			v := *(*uint32)(unsafe.Pointer(&row[x*4]))
			dst[x*4+0] = byte((v >> 20) & 0xff)
			dst[x*4+1] = byte((v >> 10) & 0xff)
			dst[x*4+2] = byte(v & 0xff)
			dst[x*4+3] = 0xff
		}
	}
	return r.buf, nil
}

func (r *d3d11Readback) ensure(width, height int, format uint32) error {
	if r.tex != 0 && r.width == width && r.height == height && r.format == format {
		return nil
	}
	if r.tex != 0 {
		comRelease(r.tex)
		r.tex = 0
	}
	desc := d3d11Texture2DDesc{
		Width:          uint32(width),
		Height:         uint32(height),
		MipLevels:      1,
		ArraySize:      1,
		Format:         format,
		SampleCount:    1,
		Usage:          d3d11UsageStaging,
		CPUAccessFlags: d3d11CPURead,
	}
	var tex uintptr
	hr := comCall(r.dev, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&tex)))
	if int32(hr) < 0 || tex == 0 {
		return errors.New("screen: create D3D11 staging texture")
	}
	r.tex, r.width, r.height, r.format = tex, width, height, format
	return nil
}

func (r *d3d11Readback) Close() {
	if r == nil {
		return
	}
	if r.tex != 0 {
		comRelease(r.tex)
		r.tex = 0
	}
	r.buf = nil
}

func dxgiFormatFor(format capture.Format) uint32 {
	switch format {
	case capture.FormatBGRA8:
		return dxgiFormatB8G8R8A8
	case capture.FormatRGB10A2:
		return dxgiFormatR10G10B10A2
	}
	return dxgiFormatUnknown
}
