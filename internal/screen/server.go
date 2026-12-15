//go:build !android && !ios

package screen

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"time"

	"portrait/internal/overlay"
)

// Backend captures display frames and optionally injects pointer/keyboard input.
type Backend interface {
	Name() string
	InputSupported() bool
	Capture(ctx context.Context, req Request) (EncodedFrame, error)
	SendInput(ctx context.Context, ev InputEvent, width, height int) error
	Close() error
}

// EncodedFrame is one codec-ready frame. Codec is "h264", "hevc", or "av1".
type EncodedFrame struct {
	Codec    string
	Data     []byte
	Keyframe bool
	Width    int
	Height   int
	PTS      int64
}

type keyframeRequester interface {
	RequestKeyframe()
}

type displayReporter interface {
	DisplayID() string
}

type windowReporter interface {
	WindowState() (id, title, app string)
}

// Handler exposes the remote desktop streaming service over the mesh overlay.
func Handler(allowed func() bool) overlay.ServiceHandler {
	return func(ctx context.Context, rawArgs json.RawMessage) (overlay.ServiceSession, error) {
		if allowed != nil && !allowed() {
			return nil, errors.New("screen: remote access is disabled on this node")
		}
		var req Request
		if len(rawArgs) > 0 && string(rawArgs) != "null" {
			if err := json.Unmarshal(rawArgs, &req); err != nil {
				return nil, err
			}
		}
		switch req.Op {
		case OpListWindows, OpListApps, OpLaunchApp, OpAppIcon, OpPermissions, OpRequestPerm:
			return func(stream net.Conn) {
				serveControlOp(ctx, stream, req)
			}, nil
		}
		req = req.Normalized()

		backend, err := newPlatformBackend()
		if err != nil {
			return nil, err
		}
		return func(stream net.Conn) {
			serveSession(ctx, stream, backend, req)
		}, nil
	}
}

func serveControlOp(ctx context.Context, stream net.Conn, req Request) {
	defer stream.Close()
	_ = stream.SetWriteDeadline(time.Now().Add(15 * time.Second))
	switch req.Op {
	case OpListWindows:
		displays, _ := platformDisplays()
		windows, err := platformWindows()
		if err != nil {
			_ = WriteFrame(stream, FrameError, []byte(err.Error()))
			return
		}
		if displays == nil {
			displays = []DisplayInfo{}
		}
		if windows == nil {
			windows = []WindowInfo{}
		}
		_ = WriteJSONFrame(stream, FrameInfo, WindowsResponse{
			Platform: runtime.GOOS,
			Displays: displays,
			Windows:  windows,
		})
	case OpListApps:
		apps, err := platformApps()
		if err != nil {
			_ = WriteFrame(stream, FrameError, []byte(err.Error()))
			return
		}
		if apps == nil {
			apps = []AppInfo{}
		}
		_ = WriteJSONFrame(stream, FrameInfo, AppsResponse{
			Platform: runtime.GOOS,
			Apps:     apps,
		})
	case OpLaunchApp:
		before, _ := platformWindows()
		beforeIDs := make(map[string]bool, len(before))
		for _, w := range before {
			beforeIDs[w.ID] = true
		}
		bundleID, hints := platformAppHints(req.AppID, req.AppPath)
		launchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		appName, err := launchPlatformApp(launchCtx, req.AppID, req.AppPath)
		cancel()
		if err != nil {
			_ = WriteFrame(stream, FrameError, []byte(err.Error()))
			return
		}
		if appName != "" {
			hints = append(hints, appName)
		}
		matched, windows := waitLaunchedWindow(ctx, beforeIDs, bundleID, hints)
		if windows == nil {
			windows = []WindowInfo{}
		}
		_ = WriteJSONFrame(stream, FrameInfo, LaunchResponse{
			OK:      true,
			App:     appName,
			Window:  matched,
			Windows: windows,
		})
	case OpAppIcon:
		data, contentType, err := cachedAppIcon(req.AppID, req.AppPath, req.AppIcon)
		if err != nil || len(data) == 0 {
			msg := "screen: icon not found"
			if err != nil {
				msg = err.Error()
			}
			_ = WriteFrame(stream, FrameError, []byte(msg))
			return
		}
		// Prefix with "<content-type>\n" followed by raw image bytes.
		payload := make([]byte, 0, len(contentType)+1+len(data))
		payload = append(payload, contentType...)
		payload = append(payload, '\n')
		payload = append(payload, data...)
		_ = WriteFrame(stream, FrameIcon, payload)
	case OpPermissions:
		_ = WriteJSONFrame(stream, FrameInfo, platformPermissions())
	case OpRequestPerm:
		if err := requestPlatformPermission(req.Permission); err != nil {
			_ = WriteFrame(stream, FrameError, []byte(err.Error()))
			return
		}
		_ = WriteJSONFrame(stream, FrameInfo, platformPermissions())
	}
}

// HandlerWithBackend is the test seam used by screen backend tests.
func HandlerWithBackend(allowed func() bool, makeBackend func() (Backend, error)) overlay.ServiceHandler {
	return func(ctx context.Context, rawArgs json.RawMessage) (overlay.ServiceSession, error) {
		if allowed != nil && !allowed() {
			return nil, errors.New("screen: remote access is disabled on this node")
		}
		var req Request
		if len(rawArgs) > 0 && string(rawArgs) != "null" {
			if err := json.Unmarshal(rawArgs, &req); err != nil {
				return nil, err
			}
		}
		req = req.Normalized()
		backend, err := makeBackend()
		if err != nil {
			return nil, err
		}
		return func(stream net.Conn) {
			serveSession(ctx, stream, backend, req)
		}, nil
	}
}

func serveSession(parentCtx context.Context, stream net.Conn, backend Backend, initial Request) {
	defer stream.Close()
	defer backend.Close()
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var writeMu sync.Mutex
	sendFrame := func(kind byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = stream.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return WriteFrame(stream, kind, payload)
	}
	sendJSON := func(kind byte, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return sendFrame(kind, raw)
	}

	stateMu := sync.RWMutex{}
	cfg := initial
	var cfgSeq uint64
	width, height := 0, 0

	var audioMu sync.Mutex
	var audio *audioStream
	startAudio := func() bool {
		audioMu.Lock()
		defer audioMu.Unlock()
		if audio != nil {
			return audio.Ready()
		}
		next, err := startScreenAudio(ctx, sendFrame)
		if err != nil {
			return false
		}
		audio = next
		return false
	}
	stopAudio := func() {
		audioMu.Lock()
		a := audio
		audio = nil
		audioMu.Unlock()
		if a != nil {
			a.Close()
		}
	}
	defer stopAudio()
	if cfg.Audio {
		startAudio()
	}
	clip, _ := startClipboard(ctx, sendFrame)
	defer clip.Close()

	go func() {
		defer cancel()
		for {
			kind, payload, err := ReadFrame(stream)
			if err != nil {
				return
			}
			switch kind {
			case FrameConfig:
				var next struct {
					Keyframe bool    `json:"keyframe"`
					Codec    *string `json:"codec"`
					Accept   *string `json:"accept"`
					Display  *string `json:"display"`
					Window   *string `json:"window"`
					FPS      *int    `json:"fps"`
					MaxWidth *int    `json:"maxWidth"`
					Bitrate  *int    `json:"bitrate"`
					Audio    *bool   `json:"audio"`
				}
				if json.Unmarshal(payload, &next) == nil {
					stateMu.Lock()
					if next.Codec != nil {
						cfg.Codec = *next.Codec
					}
					if next.Accept != nil {
						cfg.Accept = *next.Accept
					}
					if next.Display != nil {
						cfg.Display = *next.Display
					}
					if next.Window != nil {
						cfg.Window = *next.Window
					}
					if next.FPS != nil {
						cfg.FPS = *next.FPS
					}
					if next.MaxWidth != nil {
						cfg.MaxWidth = *next.MaxWidth
					}
					if next.Bitrate != nil {
						cfg.Bitrate = *next.Bitrate
					}
					if next.Audio != nil {
						cfg.Audio = *next.Audio
					}
					cfg = cfg.Normalized()
					cfgSeq++
					stateMu.Unlock()
					if next.Audio != nil {
						if *next.Audio {
							startAudio()
						} else {
							stopAudio()
						}
					}
					if next.Keyframe {
						if requester, ok := backend.(keyframeRequester); ok {
							requester.RequestKeyframe()
						}
					}
				}
			case FrameInput:
				if !backend.InputSupported() {
					continue
				}
				var ev InputEvent
				if json.Unmarshal(payload, &ev) != nil {
					continue
				}
				stateMu.RLock()
				w, h := width, height
				stateMu.RUnlock()
				if w > 0 && h > 0 {
					inCtx, inCancel := context.WithTimeout(ctx, 2*time.Second)
					_ = backend.SendInput(inCtx, ev, w, h)
					inCancel()
				}
			case FrameClipboard:
				_ = clip.Apply(payload)
			}
		}
	}()

	var videoWireBuf []byte
	encodeFrame := func(frame EncodedFrame) error {
		switch frame.Codec {
		case "h264", "hevc", "av1":
			payloadLen := 9 + len(frame.Data)
			if payloadLen > maxFrameBytes {
				return fmt.Errorf("screen: frame too large (%d bytes)", payloadLen)
			}
			total := 5 + payloadLen
			if cap(videoWireBuf) < total {
				videoWireBuf = make([]byte, total)
			} else {
				videoWireBuf = videoWireBuf[:total]
			}
			videoWireBuf[0] = FrameVideo
			binary.BigEndian.PutUint32(videoWireBuf[1:5], uint32(payloadLen))
			if frame.Keyframe {
				videoWireBuf[5] = 1
			} else {
				videoWireBuf[5] = 0
			}
			binary.BigEndian.PutUint64(videoWireBuf[6:14], uint64(frame.PTS))
			copy(videoWireBuf[14:], frame.Data)
			writeMu.Lock()
			_ = stream.SetWriteDeadline(time.Now().Add(15 * time.Second))
			_, err := stream.Write(videoWireBuf)
			writeMu.Unlock()
			return err
		default:
			return errors.New("screen: unsupported video codec " + frame.Codec)
		}
	}

	const minAdaptBitrate = 1500
	var lastCfgSeq uint64
	adaptBitrate := 0
	lastStepDown := time.Time{}
	fastSince := time.Time{}

	var sentW, sentH int
	var lastInfo string
	var lastCodec string
	var lastCodecString string
	var lastErrMsg string

	// Refresh display and window inventories in the background so slow OS
	// queries never stall the video capture/encode loop.
	var invMu sync.RWMutex
	var displays []DisplayInfo
	var windows []WindowInfo
	refreshInventory := func() {
		d, derr := platformDisplays()
		w, werr := platformWindows()
		invMu.Lock()
		if derr == nil {
			displays = d
		}
		if werr == nil {
			windows = w
		}
		invMu.Unlock()
	}
	go func() {
		refreshInventory()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refreshInventory()
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		stateMu.RLock()
		cur := cfg
		seq := cfgSeq
		stateMu.RUnlock()

		requestedBitrate := cur.Bitrate
		if requestedBitrate <= 0 {
			requestedBitrate = autoBitrate(cur)
		}
		if adaptBitrate == 0 || seq != lastCfgSeq {
			lastCfgSeq = seq
			adaptBitrate = requestedBitrate
			fastSince = time.Time{}
		}
		cur.Bitrate = adaptBitrate

		captureCtx, captureCancel := context.WithTimeout(ctx, 5*time.Second)
		frame, err := backend.Capture(captureCtx, cur)
		captureCancel()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			msg := err.Error()
			if msg != lastErrMsg {
				lastErrMsg = msg
				if sendFrame(FrameError, []byte(msg)) != nil {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		lastErrMsg = ""
		if len(frame.Data) == 0 {
			if width == 0 || height == 0 {
				continue
			}
			frame.Width, frame.Height = width, height
			if frame.Codec == "" {
				frame.Codec = lastCodec
			}
		} else {
			if frame.Codec != lastCodec {
				lastCodecString = ""
			}
			lastCodec = frame.Codec
			if cs := videoCodecString(frame); cs != "" {
				lastCodecString = cs
			}
		}

		stateMu.Lock()
		width, height = frame.Width, frame.Height
		stateMu.Unlock()
		audioMu.Lock()
		infoAudio := audio != nil && audio.Ready()
		audioMu.Unlock()
		info := Info{
			Width:          frame.Width,
			Height:         frame.Height,
			Platform:       runtime.GOOS,
			Backend:        backend.Name(),
			InputSupported: backend.InputSupported(),
			Codec:          frame.Codec,
			CodecString:    lastCodecString,
			Target:         "display",
			Audio:          infoAudio,
			Clipboard:      clip != nil,
		}
		if reporter, ok := backend.(displayReporter); ok {
			info.Display = reporter.DisplayID()
		}
		if reporter, ok := backend.(windowReporter); ok {
			if wid, title, app := reporter.WindowState(); wid != "" {
				info.Target = "window"
				info.Window = wid
				info.WindowTitle = title
				info.WindowApp = app
			}
		}
		if blocker, ok := backend.(interface{ InputBlocked() bool }); ok {
			info.InputBlocked = blocker.InputBlocked()
		}
		invMu.RLock()
		curDisplays := displays
		curWindows := windows
		invMu.RUnlock()
		if curDisplays != nil {
			info.Displays = curDisplays
			if info.Target == "display" && info.Display == "" {
				for _, d := range curDisplays {
					if d.Primary {
						info.Display = d.ID
					}
				}
			}
		}
		if curWindows != nil {
			info.Windows = curWindows
		}
		infoJSON, _ := json.Marshal(info)
		if sentW != frame.Width || sentH != frame.Height || string(infoJSON) != lastInfo {
			sentW, sentH = frame.Width, frame.Height
			lastInfo = string(infoJSON)
			if err := sendJSON(FrameInfo, info); err != nil {
				return
			}
		}

		if len(frame.Data) > 0 {
			writeStart := time.Now()
			if err := encodeFrame(frame); err != nil {
				return
			}
			writeDur := time.Since(writeStart)
			now := time.Now()
			frameBudget := time.Second / time.Duration(max(cur.FPS, 30))
			if writeDur > frameBudget {
				fastSince = time.Time{}
				if lastStepDown.IsZero() || now.Sub(lastStepDown) >= 400*time.Millisecond {
					next := adaptBitrate * 3 / 4
					if estKbps := int(float64(len(frame.Data)*8) / writeDur.Seconds() / 1000.0); estKbps > 0 && estKbps < next {
						next = (next + estKbps) / 2
					}
					if next < minAdaptBitrate {
						next = minAdaptBitrate
					}
					if next < adaptBitrate {
						adaptBitrate = next
						lastStepDown = now
					}
				}
			} else if writeDur < frameBudget/3 && adaptBitrate < requestedBitrate {
				if fastSince.IsZero() {
					fastSince = now
				} else if now.Sub(fastSince) >= 2*time.Second {
					step := max(500, adaptBitrate/6)
					adaptBitrate = min(requestedBitrate, adaptBitrate+step)
					fastSince = now
				}
			} else {
				fastSince = time.Time{}
			}
		}
	}
}

// videoCodecString reads the H.264 profile and level from the SPS carried by
// a keyframe. Strict WebCodecs implementations want the real avc1.PPCCLL
// string, not a generic baseline profile.
func videoCodecString(frame EncodedFrame) string {
	if frame.Codec != "h264" || len(frame.Data) == 0 {
		return ""
	}
	for off := 0; off+4 < len(frame.Data); {
		j := bytes.Index(frame.Data[off:], []byte{0, 0, 1})
		if j < 0 {
			break
		}
		p := off + j + 3
		if p+3 < len(frame.Data) && frame.Data[p]&0x1f == 7 {
			return fmt.Sprintf("avc1.%02X%02X%02X", frame.Data[p+1], frame.Data[p+2], frame.Data[p+3])
		}
		off = p
	}
	return ""
}
