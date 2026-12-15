//go:build (darwin) && !android && !ios

package screen

import (
	"errors"
	"time"
)

type screenFormat uint8

const (
	screenFormatBGRA8 screenFormat = iota + 1
	screenFormatNV12
)

type screenFrame struct {
	Surface   uintptr
	Format    screenFormat
	Width     int
	Height    int
	Presented time.Duration
	Acquired  time.Duration
}

type screenAdapter struct {
	Vendor uint32
	Name   string
}

const screenVendorApple = 0x106b

type screenDisplay struct {
	ID      string
	Name    string
	Adapter screenAdapter
	X       int
	Y       int
	Width   int
	Height  int
	Refresh float64
	Primary bool
}

type screenSource interface {
	Next(timeout time.Duration) (screenFrame, error)
	Release() error
	Close() error
}

var errScreenTimeout = errors.New("screen: no new frame")

type videoCodec uint8

const (
	videoH264 videoCodec = iota + 1
	videoHEVC
)

type videoChroma uint8

const (
	videoNV12 videoChroma = iota + 1
	videoP010
)

func (c videoChroma) TenBit() bool { return c == videoP010 }
func (c videoChroma) Full() bool   { return false }

type videoConfig struct {
	Codec              videoCodec
	Chroma             videoChroma
	Source             screenFormat
	Width              int
	Height             int
	FPS                int
	BitrateKbps        int
	Slices             int
	SubFrame           bool
	IntraRefreshPeriod int
}

type videoPacket struct {
	Data     []byte
	Keyframe bool
	PTS      int64
}

type videoCaps struct {
	Adapter screenAdapter
	Codecs  []videoCodec
	Chroma  map[videoCodec][]videoChroma
}

func (c videoConfig) Validate() error {
	if c.Codec != videoH264 && c.Codec != videoHEVC {
		return errVideoUnsupported
	}
	if c.Width <= 0 || c.Height <= 0 || c.FPS <= 0 || c.BitrateKbps <= 0 {
		return errors.New("video: invalid stream configuration")
	}
	return nil
}

type videoEncoder interface {
	Caps() videoCaps
	Encode(frame screenFrame, forceKey bool, dst []byte) (videoPacket, error)
	SetBitrate(kbps int) error
	Close() error
}

var (
	errVideoUnsupported = errors.New("video: unsupported")
	errVideoDropped     = errors.New("video: frame dropped")
)
