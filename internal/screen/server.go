package screen

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	Capture(ctx context.Context, req Request) (jpegBytes []byte, width int, height int, err error)
	SendInput(ctx context.Context, ev InputEvent, width, height int) error
}

// Handler exposes the remote desktop streaming service over the mesh overlay.
func Handler(allowed func() bool) overlay.ServiceHandler {
	return HandlerWithBackend(allowed, newPlatformBackend)
}

// HandlerWithBackend creates a remote desktop service handler using a custom
// backend constructor (used in tests).
func HandlerWithBackend(allowed func() bool, makeBackend func() (Backend, error)) overlay.ServiceHandler {
	return func(ctx context.Context, rawArgs json.RawMessage) (overlay.ServiceSession, error) {
		if allowed != nil && !allowed() {
			return nil, errors.New("screen: remote access is disabled on this node")
		}
		var req Request
		if len(rawArgs) > 0 && string(rawArgs) != "null" {
			_ = json.Unmarshal(rawArgs, &req)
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

	var stateMu sync.RWMutex
	cfg := initial.Normalized()
	var screenW, screenH int

	go func() {
		defer cancel()
		for {
			kind, payload, err := ReadFrame(stream)
			if err != nil {
				return
			}
			switch kind {
			case FrameConfig:
				var next Request
				if json.Unmarshal(payload, &next) == nil {
					stateMu.Lock()
					cfg = next.Normalized()
					stateMu.Unlock()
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
				w, h := screenW, screenH
				stateMu.RUnlock()
				if w > 0 && h > 0 {
					inCtx, inCancel := context.WithTimeout(ctx, 2*time.Second)
					_ = backend.SendInput(inCtx, ev, w, h)
					inCancel()
				}
			}
		}
	}()

	var lastHash [32]byte
	var hasHash bool
	var sentW, sentH int
	var lastErrMsg string

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		stateMu.RLock()
		cur := cfg
		stateMu.RUnlock()

		started := time.Now()
		capCtx, capCancel := context.WithTimeout(ctx, 5*time.Second)
		jpegData, w, h, err := backend.Capture(capCtx, cur)
		capCancel()
		if err != nil {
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

		if w != sentW || h != sentH {
			stateMu.Lock()
			screenW, screenH = w, h
			stateMu.Unlock()
			sentW, sentH = w, h
			if err := sendJSON(FrameInfo, Info{
				Width:          w,
				Height:         h,
				Platform:       runtime.GOOS,
				Backend:        backend.Name(),
				InputSupported: backend.InputSupported(),
			}); err != nil {
				return
			}
		}

		sum := sha256.Sum256(jpegData)
		if !hasHash || sum != lastHash {
			lastHash = sum
			hasHash = true
			if err := sendFrame(FrameJPEG, jpegData); err != nil {
				return
			}
		}

		interval := time.Second / time.Duration(cur.FPS)
		if wait := interval - time.Since(started); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
}
