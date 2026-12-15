package screen

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ServiceName is the mesh overlay service identifier for remote desktop streaming.
const ServiceName = "screen"

const (
	OpStream      = ""
	OpListWindows = "list_windows"
	OpListApps    = "list_apps"
	OpLaunchApp   = "launch_app"
	OpAppIcon     = "app_icon"
	OpPermissions = "permissions"
	OpRequestPerm = "request_permission"
)

const (
	FrameInfo      byte = 1
	FrameError     byte = 3
	FrameVideo     byte = 4
	FrameAudio     byte = 5
	FrameClipboard byte = 6
	FrameIcon      byte = 7
	FrameConfig    byte = 10
	FrameInput     byte = 11

	maxFrameBytes = 8 << 20
)

// Request configures the initial remote desktop stream quality and frame rate,
// or invokes a lightweight desktop query/launch operation.
type Request struct {
	// Op is "" (stream), "list_windows", "list_apps", or "launch_app".
	Op string `json:"op,omitempty"`
	// Codec is "auto", "h264", "hevc", or "av1". Auto picks the best
	// codec the host can encode for the client.
	Codec string `json:"codec,omitempty"`
	// Accept is the comma-separated codec priority the client can decode.
	Accept  string `json:"accept,omitempty"`
	Display string `json:"display,omitempty"`
	// Window selects a single desktop window by platform window ID (fusion mode).
	Window  string `json:"window,omitempty"`
	AppID   string `json:"appId,omitempty"`
	AppPath string `json:"appPath,omitempty"`
	AppIcon string `json:"appIcon,omitempty"`
	// Permission selects "screen" or "accessibility" for OpRequestPerm.
	Permission string `json:"permission,omitempty"`
	FPS        int    `json:"fps,omitempty"`
	MaxWidth   int    `json:"maxWidth,omitempty"`
	Bitrate    int    `json:"bitrate,omitempty"`
	Audio      bool   `json:"audio,omitempty"`
}

// Normalized clamps request values into safe runtime ranges.
func (r Request) Normalized() Request {
	r.Codec = normalizeCodec(r.Codec)
	if r.FPS <= 0 {
		r.FPS = 60
	}
	if r.FPS > 60 {
		r.FPS = 60
	}
	if r.MaxWidth <= 0 {
		r.MaxWidth = 1920
	}
	if r.MaxWidth < 480 {
		r.MaxWidth = 480
	}
	if r.MaxWidth > 2560 {
		r.MaxWidth = 2560
	}
	if r.Bitrate > 0 {
		if r.Bitrate < 500 {
			r.Bitrate = 500
		}
		if r.Bitrate > 50000 {
			r.Bitrate = 50000
		}
	}
	return r
}

func normalizeCodec(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "", "auto":
		return "auto"
	case "h264", "avc":
		return "h264"
	case "hevc", "h265":
		return "hevc"
	case "av1":
		return "av1"
	}
	return "auto"
}

// autoBitrate picks an initial CBR target for the viewer's "auto" bitrate
// option. The session still adapts downward and back up to this target.
func autoBitrate(req Request) int {
	if req.MaxWidth >= 2400 {
		if req.FPS >= 60 {
			return 32000
		}
		return 16000
	}
	if req.MaxWidth >= 1920 || req.FPS >= 60 {
		return 16000
	}
	return 8000
}

func requestCodecHint(req Request) string {
	if req.Codec != "" && req.Codec != "auto" {
		return req.Codec
	}
	if strings.TrimSpace(req.Accept) != "" {
		return req.Accept
	}
	return "auto"
}

// DisplayInfo describes one capturable display.
type DisplayInfo struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	X       int     `json:"x,omitempty"`
	Y       int     `json:"y,omitempty"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Refresh float64 `json:"refresh,omitempty"`
	Primary bool    `json:"primary,omitempty"`
}

// WindowInfo describes one capturable desktop window for single-window fusion mode.
type WindowInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	App      string `json:"app"`
	BundleID string `json:"bundleId,omitempty"`
	PID      int    `json:"pid,omitempty"`
	X        int    `json:"x,omitempty"`
	Y        int    `json:"y,omitempty"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	OnScreen bool   `json:"onScreen,omitempty"`
}

// AppInfo describes an installed desktop application that can be launched on the host.
type AppInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
	Icon string `json:"icon,omitempty"`
}

// WindowsResponse is returned by OpListWindows.
type WindowsResponse struct {
	Platform string        `json:"platform"`
	Displays []DisplayInfo `json:"displays"`
	Windows  []WindowInfo  `json:"windows"`
}

// AppsResponse is returned by OpListApps.
type AppsResponse struct {
	Platform string    `json:"platform"`
	Apps     []AppInfo `json:"apps"`
}

// LaunchResponse is returned by OpLaunchApp.
type LaunchResponse struct {
	OK      bool         `json:"ok"`
	App     string       `json:"app,omitempty"`
	Window  *WindowInfo  `json:"window,omitempty"`
	Windows []WindowInfo `json:"windows,omitempty"`
}

// PermissionsResponse reports host remote-desktop and input permissions.
type PermissionsResponse struct {
	Platform        string `json:"platform"`
	ScreenRecording bool   `json:"screenRecording"`
	Accessibility   bool   `json:"accessibility"`
	CanRequest      bool   `json:"canRequest,omitempty"`
	ScreenHint      string `json:"screenHint,omitempty"`
	InputHint       string `json:"inputHint,omitempty"`
}

// Info describes the remote desktop dimensions and capture capabilities.
type Info struct {
	Width          int           `json:"width"`
	Height         int           `json:"height"`
	Platform       string        `json:"platform"`
	Backend        string        `json:"backend"`
	InputSupported bool          `json:"inputSupported"`
	Codec          string        `json:"codec,omitempty"`
	CodecString    string        `json:"codecString,omitempty"`
	Target         string        `json:"target,omitempty"`
	Display        string        `json:"display,omitempty"`
	Displays       []DisplayInfo `json:"displays,omitempty"`
	Window         string        `json:"window,omitempty"`
	WindowTitle    string        `json:"windowTitle,omitempty"`
	WindowApp      string        `json:"windowApp,omitempty"`
	Windows        []WindowInfo  `json:"windows,omitempty"`
	Audio          bool          `json:"audio,omitempty"`
	Clipboard      bool          `json:"clipboard,omitempty"`
	// InputBlocked means the host desktop refuses input (a locked session).
	InputBlocked bool `json:"inputBlocked,omitempty"`
}

// ClipboardText is a UTF-8 clipboard item exchanged with the WebUI.
type ClipboardText struct {
	Text string `json:"text"`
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
	Down   bool    `json:"down,omitempty"`
	Key    string  `json:"key,omitempty"`
	Usage  uint16  `json:"usage,omitempty"`
	Mods   uint8   `json:"mods,omitempty"`
	System bool    `json:"system,omitempty"`
	Text   string  `json:"text,omitempty"`
	Ctrl   bool    `json:"ctrl,omitempty"`
	Alt    bool    `json:"alt,omitempty"`
	Shift  bool    `json:"shift,omitempty"`
	Meta   bool    `json:"meta,omitempty"`

	Index   uint8  `json:"index,omitempty"`
	Buttons uint32 `json:"buttons,omitempty"`
	LT      uint8  `json:"lt,omitempty"`
	RT      uint8  `json:"rt,omitempty"`
	LX      int16  `json:"lx,omitempty"`
	LY      int16  `json:"ly,omitempty"`
	RX      int16  `json:"rx,omitempty"`
	RY      int16  `json:"ry,omitempty"`
}

// WriteFrame writes one length-prefixed frame to w.
func WriteFrame(w io.Writer, kind byte, payload []byte) error {
	if len(payload) > maxFrameBytes {
		return fmt.Errorf("screen: frame too large (%d bytes)", len(payload))
	}
	if len(payload) == 0 {
		var hdr [5]byte
		hdr[0] = kind
		_, err := w.Write(hdr[:])
		return err
	}
	buf := make([]byte, 5+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(payload)))
	copy(buf[5:], payload)
	_, err := w.Write(buf)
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

// Stable error prefixes the WebUI recognizes and localizes.
var (
	ErrPermission       = errors.New("screen: screen recording permission required")
	errVideoUnavailable = errors.New("screen: no supported hardware video encoder")
)
