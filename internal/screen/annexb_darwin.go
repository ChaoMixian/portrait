//go:build !android && !ios

package screen

import (
	"encoding/binary"
	"errors"
	"unsafe"
)

var (
	cmHEVCParameterSetAtIndex func(f uintptr, i uint, set *uintptr, size *uint, count *uint, nalLen *int32) int32
	cmH264ParameterSetAtIndex func(f uintptr, i uint, set *uintptr, size *uint, count *uint, nalLen *int32) int32
)

func init() {
	Register(&cmHEVCParameterSetAtIndex, CoreMedia, "CMVideoFormatDescriptionGetHEVCParameterSetAtIndex")
	Register(&cmH264ParameterSetAtIndex, CoreMedia, "CMVideoFormatDescriptionGetH264ParameterSetAtIndex")
}

// WrapAnnexB converts VideoToolbox AVCC sample buffers into Annex-B access
// units with parameter sets in front of every keyframe.
func WrapAnnexB(enc videoEncoder) videoEncoder {
	v, ok := enc.(*vtEncoder)
	if !ok {
		return enc
	}
	v.Keep = true
	return &annexBEncoder{vtEncoder: v, codec: v.cfg.Codec}
}

type annexBEncoder struct {
	*vtEncoder
	codec videoCodec
	raw   []byte
}

func (e *annexBEncoder) Encode(f screenFrame, forceKey bool, dst []byte) (videoPacket, error) {
	pkt, err := e.vtEncoder.Encode(f, forceKey, e.raw[:0])
	if err != nil {
		return pkt, err
	}
	e.raw = pkt.Data
	sbuf := e.vtEncoder.LastSample
	e.vtEncoder.LastSample = 0
	defer CFRelease(sbuf)

	out := dst[:0]
	if pkt.Keyframe {
		out, err = appendParameterSets(out, sbuf, e.codec)
		if err != nil {
			return videoPacket{}, err
		}
	}
	raw := pkt.Data
	for len(raw) >= 4 {
		n := int(binary.BigEndian.Uint32(raw))
		if n <= 0 || n > len(raw)-4 {
			return videoPacket{}, errors.New("vt: truncated NAL unit")
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, raw[4:4+n]...)
		raw = raw[4+n:]
	}
	pkt.Data = out
	return pkt, nil
}

func appendParameterSets(out []byte, sbuf uintptr, codec videoCodec) ([]byte, error) {
	f := cmSampleBufferGetFormatDescription(sbuf)
	if f == 0 {
		return out, errors.New("vt: sample buffer has no format description")
	}
	var count uint
	if codec == videoH264 {
		count = 2
	} else {
		count = 1
	}
	for i := uint(0); i < count; i++ {
		var p uintptr
		var size uint
		var nalLen int32
		var st int32
		if codec == videoH264 {
			st = cmH264ParameterSetAtIndex(f, i, &p, &size, &count, &nalLen)
		} else {
			st = cmHEVCParameterSetAtIndex(f, i, &p, &size, &count, &nalLen)
		}
		if st != 0 {
			return out, errors.New("vt: read parameter set")
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, unsafe.Slice((*byte)(cPtr(p)), size)...)
	}
	return out, nil
}

func cPtr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

var _ videoEncoder = (*annexBEncoder)(nil)
