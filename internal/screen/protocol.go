package screen

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
)

// ServiceName is the mesh overlay service identifier for remote desktop streaming.
const ServiceName = "screen"

const (
	FrameInfo   byte = 1
	FrameJPEG   byte = 2
	FrameError  byte = 3
	FrameConfig byte = 10
	FrameInput  byte = 11

	maxFrameBytes = 8 << 20
)

// Request configures the initial remote desktop stream quality and frame rate.
type Request struct {
	FPS      int `json:"fps,omitempty"`
	Quality  int `json:"quality,omitempty"`
	MaxWidth int `json:"maxWidth,omitempty"`
}

// Normalized clamps request values into safe runtime ranges.
func (r Request) Normalized() Request {
	if r.FPS <= 0 {
		r.FPS = 5
	}
	if r.FPS > 15 {
		r.FPS = 15
	}
	if r.Quality <= 0 {
		r.Quality = 65
	}
	if r.Quality < 25 {
		r.Quality = 25
	}
	if r.Quality > 92 {
		r.Quality = 92
	}
	if r.MaxWidth <= 0 {
		r.MaxWidth = 1280
	}
	if r.MaxWidth < 480 {
		r.MaxWidth = 480
	}
	if r.MaxWidth > 2560 {
		r.MaxWidth = 2560
	}
	return r
}

// Info describes the remote desktop dimensions and capture capabilities.
type Info struct {
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Platform       string `json:"platform"`
	Backend        string `json:"backend"`
	InputSupported bool   `json:"inputSupported"`
}

// InputEvent represents a pointer or keyboard action sent by the viewer.
// X and Y are normalized coordinates in [0, 1] relative to the captured display.
type InputEvent struct {
	Type   string  `json:"type"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	Button int     `json:"button,omitempty"`
	Double bool    `json:"double,omitempty"`
	DX     int     `json:"dx,omitempty"`
	DY     int     `json:"dy,omitempty"`
	Key    string  `json:"key,omitempty"`
	Text   string  `json:"text,omitempty"`
	Ctrl   bool    `json:"ctrl,omitempty"`
	Alt    bool    `json:"alt,omitempty"`
	Shift  bool    `json:"shift,omitempty"`
	Meta   bool    `json:"meta,omitempty"`
}

// WriteFrame writes one length-prefixed frame to w.
func WriteFrame(w io.Writer, kind byte, payload []byte) error {
	if len(payload) > maxFrameBytes {
		return fmt.Errorf("screen: frame too large (%d bytes)", len(payload))
	}
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads one length-prefixed frame from r.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(hdr[1:5])
	if size > maxFrameBytes {
		return 0, nil, errors.New("screen: incoming frame exceeds maximum size")
	}
	payload := make([]byte, size)
	if size > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], payload, nil
}

// WriteJSONFrame marshals v as JSON and writes it as a typed frame.
func WriteJSONFrame(w io.Writer, kind byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFrame(w, kind, raw)
}

// encodeImageJPEG optionally scales img down to maxWidth and encodes it as JPEG.
func encodeImageJPEG(img image.Image, maxWidth, quality int) ([]byte, int, int, error) {
	bounds := img.Bounds()
	origW := bounds.Dx()
	origH := bounds.Dy()
	if origW <= 0 || origH <= 0 {
		return nil, 0, 0, errors.New("screen: empty frame")
	}
	target := img
	if maxWidth > 0 && origW > maxWidth {
		newW := maxWidth
		newH := origH * newW / origW
		if newH < 1 {
			newH = 1
		}
		target = scaleDownImage(img, newW, newH)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, target, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), origW, origH, nil
}

func scaleDownImage(src image.Image, dstW, dstH int) *image.RGBA {
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range dstH {
		sy := bounds.Min.Y + y*srcH/dstH
		for x := range dstW {
			sx := bounds.Min.X + x*srcW/dstW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func clampCoord(v float64, limit int) int {
	if limit <= 1 {
		return 0
	}
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	return int(v * float64(limit-1))
}

func fmtErr(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

// Stable error prefixes the WebUI recognizes and localizes.
var (
	ErrPermission = errors.New("screen: screen recording permission required")
	ErrCapture    = errors.New("screen: capture failed")
)
