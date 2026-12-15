//go:build !android && !ios

package screen

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pinput "github.com/planckdotgg/planck/pkg/input"
)

type fakeH264Backend struct {
	frame     EncodedFrame
	keyframes atomic.Int32
}

func (b *fakeH264Backend) Name() string         { return "fake-h264" }
func (b *fakeH264Backend) InputSupported() bool { return true }
func (b *fakeH264Backend) Close() error         { return nil }
func (b *fakeH264Backend) RequestKeyframe()     { b.keyframes.Add(1) }
func (b *fakeH264Backend) SendInput(context.Context, InputEvent, int, int) error {
	return nil
}

func (b *fakeH264Backend) Capture(context.Context, Request) (EncodedFrame, error) {
	return b.frame, nil
}

func TestRequestNormalizeCodecCaps(t *testing.T) {
	h264 := (Request{Codec: "h264", FPS: 120, MaxWidth: 4000}).Normalized()
	if h264.FPS != 60 || h264.MaxWidth != 2560 {
		t.Fatalf("h264 normalized = %+v", h264)
	}
	if auto := (Request{}).Normalized(); auto.Codec != "auto" || auto.FPS != 60 {
		t.Fatalf("auto normalized = %+v", auto)
	}
}

func TestAutoBitrate(t *testing.T) {
	cases := []struct {
		req  Request
		want int
	}{
		{Request{MaxWidth: 1280, FPS: 30}, 8000},
		{Request{MaxWidth: 1920, FPS: 60}, 16000},
		{Request{MaxWidth: 2560, FPS: 30}, 16000},
		{Request{MaxWidth: 2560, FPS: 60}, 32000},
	}
	for _, tc := range cases {
		if got := autoBitrate(tc.req); got != tc.want {
			t.Errorf("autoBitrate(%+v) = %d, want %d", tc.req, got, tc.want)
		}
	}
}

func TestH264SessionFramesAndKeyframe(t *testing.T) {
	fake := &fakeH264Backend{frame: EncodedFrame{
		Codec: "h264", Data: []byte{0, 0, 0, 1, 0x67, 1, 2}, Keyframe: true,
		Width: 1280, Height: 720, PTS: 42,
	}}
	h := HandlerWithBackend(func() bool { return true }, func() (Backend, error) { return fake, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := h(ctx, []byte(`{"codec":"h264","fps":60,"maxWidth":1280}`))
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
	if err := json.Unmarshal(infoRaw, &info); err != nil || info.Codec != "h264" || info.Width != 1280 || info.Height != 720 {
		t.Fatalf("unexpected Info: %+v err=%v", info, err)
	}

	kind, frameRaw, err := ReadFrame(clientConn)
	if err != nil || kind != FrameVideo || len(frameRaw) < 9 {
		t.Fatalf("expected FrameVideo, got kind=%d len=%d err=%v", kind, len(frameRaw), err)
	}
	if frameRaw[0]&1 == 0 || binary.BigEndian.Uint64(frameRaw[1:9]) != 42 {
		t.Fatalf("unexpected H264 header: %v", frameRaw[:9])
	}
	if !bytes.Equal(frameRaw[9:], fake.frame.Data) {
		t.Fatalf("H264 payload mismatch")
	}

	if err := WriteJSONFrame(clientConn, FrameConfig, map[string]bool{"keyframe": true}); err != nil {
		t.Fatalf("WriteJSONFrame config: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && fake.keyframes.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if fake.keyframes.Load() == 0 {
		t.Fatal("keyframe config did not reach the backend")
	}
}

type fakeBackend struct {
	mu     sync.Mutex
	inputs []InputEvent
}

func (b *fakeBackend) Name() string         { return "fake" }
func (b *fakeBackend) InputSupported() bool { return true }

func (b *fakeBackend) Capture(_ context.Context, req Request) (EncodedFrame, error) {
	return EncodedFrame{
		Codec: "h264", Data: []byte{0, 0, 0, 1, 0x67, 1, 2, 3, 4, 5},
		Keyframe: true, Width: 1600, Height: 900, PTS: 7,
	}, nil
}

func (b *fakeBackend) Close() error { return nil }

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
	session, err := h(ctx, []byte(`{"fps":30,"maxWidth":800}`))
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

	kind, videoRaw, err := ReadFrame(clientConn)
	if err != nil || kind != FrameVideo || len(videoRaw) < 19 {
		t.Fatalf("expected FrameVideo, got kind=%d len=%d err=%v", kind, len(videoRaw), err)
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

func TestControlOpsListAppsAndWindows(t *testing.T) {
	h := Handler(func() bool { return true })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	session, err := h(ctx, []byte(`{"op":"list_apps"}`))
	if err != nil {
		t.Fatalf("list_apps handler: %v", err)
	}
	c1, s1 := net.Pipe()
	defer c1.Close()
	go session(s1)
	kind, payload, err := ReadFrame(c1)
	if err != nil {
		t.Fatalf("list_apps ReadFrame: %v", err)
	}
	if kind != FrameInfo {
		t.Fatalf("list_apps kind=%d payload=%s", kind, string(payload))
	}
	var appsResp AppsResponse
	if err := json.Unmarshal(payload, &appsResp); err != nil {
		t.Fatalf("list_apps unmarshal: %v", err)
	}
	t.Logf("platform=%s apps=%d", appsResp.Platform, len(appsResp.Apps))
	if len(appsResp.Apps) > 0 {
		first := appsResp.Apps[0]
		iconArgs, _ := json.Marshal(Request{Op: OpAppIcon, AppID: first.ID, AppPath: first.Path, AppIcon: first.Icon})
		iconSess, err := h(ctx, iconArgs)
		if err != nil {
			t.Fatalf("app_icon handler: %v", err)
		}
		ci, si := net.Pipe()
		defer ci.Close()
		go iconSess(si)
		ik, ip, err := ReadFrame(ci)
		if err != nil {
			t.Fatalf("app_icon ReadFrame: %v", err)
		}
		if ik != FrameIcon || len(ip) < 16 {
			t.Fatalf("expected FrameIcon for %s, got kind=%d len=%d (%q)", first.Name, ik, len(ip), string(ip))
		}
		t.Logf("icon for %s: %d bytes", first.Name, len(ip))
	}

	sessionW, err := h(ctx, []byte(`{"op":"list_windows"}`))
	if err != nil {
		t.Fatalf("list_windows handler: %v", err)
	}
	c2, s2 := net.Pipe()
	defer c2.Close()
	go sessionW(s2)
	kindW, payloadW, err := ReadFrame(c2)
	if err != nil {
		t.Fatalf("list_windows ReadFrame: %v", err)
	}
	t.Logf("list_windows kind=%d len=%d", kindW, len(payloadW))
	if kindW == FrameInfo {
		var winResp WindowsResponse
		if err := json.Unmarshal(payloadW, &winResp); err != nil {
			t.Fatalf("list_windows unmarshal: %v", err)
		}
		t.Logf("displays=%d windows=%d", len(winResp.Displays), len(winResp.Windows))
	} else {
		t.Logf("list_windows error: %s", string(payloadW))
	}
}

type recordingInjector struct {
	events []pinput.Event
}

func (r *recordingInjector) Inject(ev pinput.Event) error {
	r.events = append(r.events, ev)
	return nil
}

func (r *recordingInjector) Close() error { return nil }

func TestInputSinkMouseButtons(t *testing.T) {
	rec := &recordingInjector{}
	sink := &inputSink{inj: rec}
	ctx := context.Background()

	if err := sink.Send(ctx, InputEvent{Type: "down", Button: 1}, 100, 100); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := sink.Send(ctx, InputEvent{Type: "up", Button: 1, Down: true}, 100, 100); err != nil {
		t.Fatalf("up: %v", err)
	}
	if err := sink.Send(ctx, InputEvent{Type: "button", Button: 3, Down: true}, 100, 100); err != nil {
		t.Fatalf("button down: %v", err)
	}
	if err := sink.Send(ctx, InputEvent{Type: "button", Button: 3, Down: false}, 100, 100); err != nil {
		t.Fatalf("button up: %v", err)
	}

	want := []pinput.MouseButton{
		{Button: pinput.ButtonLeft, Pressed: true},
		{Button: pinput.ButtonLeft, Pressed: false},
		{Button: pinput.ButtonRight, Pressed: true},
		{Button: pinput.ButtonRight, Pressed: false},
	}
	if len(rec.events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(rec.events), len(want), rec.events)
	}
	for i, w := range want {
		got := rec.events[i]
		if got.Type != pinput.TypeMouseButton || got.Button != w {
			t.Fatalf("event[%d] = %+v, want MouseButton %+v", i, got, w)
		}
	}
}
