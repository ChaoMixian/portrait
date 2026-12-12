package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeBackend struct {
	mu     sync.Mutex
	inputs []InputEvent
}

func (b *fakeBackend) Name() string         { return "fake" }
func (b *fakeBackend) InputSupported() bool { return true }

func (b *fakeBackend) Capture(_ context.Context, req Request) ([]byte, int, int, error) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 900))
	img.Set(10, 10, color.RGBA{R: 120, G: 180, B: 240, A: 255})
	return encodeImageJPEG(img, req.MaxWidth, req.Quality)
}

func (b *fakeBackend) SendInput(_ context.Context, ev InputEvent, _, _ int) error {
	b.mu.Lock()
	b.inputs = append(b.inputs, ev)
	b.mu.Unlock()
	return nil
}

func TestFrameRoundTripAndSession(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, FrameError, []byte("hello")); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	kind, payload, err := ReadFrame(&buf)
	if err != nil || kind != FrameError || string(payload) != "hello" {
		t.Fatalf("ReadFrame = %d %q %v", kind, string(payload), err)
	}

	fb := &fakeBackend{}
	h := HandlerWithBackend(func() bool { return true }, func() (Backend, error) { return fb, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := h(ctx, []byte(`{"fps":5,"quality":60,"maxWidth":800}`))
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	go session(serverConn)

	_ = clientConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	kind, infoRaw, err := ReadFrame(clientConn)
	if err != nil || kind != FrameInfo {
		t.Fatalf("expected FrameInfo, got kind=%d err=%v", kind, err)
	}
	var info Info
	if err := json.Unmarshal(infoRaw, &info); err != nil || info.Width != 1600 || info.Height != 900 {
		t.Fatalf("unexpected Info: %+v err=%v", info, err)
	}

	kind, jpegRaw, err := ReadFrame(clientConn)
	if err != nil || kind != FrameJPEG || len(jpegRaw) < 100 {
		t.Fatalf("expected FrameJPEG, got kind=%d len=%d err=%v", kind, len(jpegRaw), err)
	}

	if err := WriteJSONFrame(clientConn, FrameInput, InputEvent{Type: "click", Button: 1, X: 0.5, Y: 0.5}); err != nil {
		t.Fatalf("WriteJSONFrame input: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fb.mu.Lock()
		n := len(fb.inputs)
		fb.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.inputs) != 1 || fb.inputs[0].Type != "click" {
		t.Fatalf("expected 1 click input, got %+v", fb.inputs)
	}
}
