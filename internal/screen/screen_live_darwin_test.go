//go:build darwin

package screen

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// TestLiveDarwinWindowInput projects a background TextEdit window and types
// into it through the session's input path; TextEdit must receive the text
// without being brought to the front.
func TestLiveDarwinWindowInput(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to drive a real window")
	}
	if err := ensureAppKit(); err != nil {
		t.Fatal(err)
	}
	objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
	osa := func(script string) string {
		out, _ := exec.Command("osascript", "-e", script).Output()
		return strings.TrimSpace(string(out))
	}
	osa(`tell application "TextEdit" to make new document with properties {text:""}`)
	defer osa(`tell application "TextEdit" to close every document saving no`)
	time.Sleep(time.Second)
	_ = exec.Command("open", "-a", "Finder").Run()
	time.Sleep(time.Second)
	wins, _ := platformWindows()
	var target WindowInfo
	for _, w := range wins {
		if strings.Contains(strings.ToLower(w.BundleID), "textedit") {
			target = w
			break
		}
	}
	if target.ID == "" {
		t.Skip("TextEdit window not found")
	}
	b, err := newPlatformBackend()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	req := Request{Window: target.ID, FPS: 60}.Normalized()
	ctx := context.Background()
	for frames := 0; frames < 5; {
		f, err := b.Capture(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Data) > 0 {
			frames++
		}
	}
	for _, ev := range []InputEvent{
		{Type: "move", X: 0.5, Y: 0.5},
		{Type: "down", Button: 1, Down: true},
		{Type: "up", Button: 1},
		{Type: "text", Text: "portrait"},
		{Type: "key", Usage: 0x28, Down: true},
		{Type: "key", Usage: 0x28},
		{Type: "wheel", DY: -120},
	} {
		if err := b.SendInput(ctx, ev, 100, 100); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	text := osa(`tell application "TextEdit" to get text of front document`)
	front := osa(`tell application "System Events" to get name of first process whose frontmost is true`)
	t.Logf("text=%q frontmost=%q", text, front)
	if !strings.HasPrefix(strings.ToLower(text), "portrait") {
		t.Fatalf("TextEdit did not receive the typed text: %q", text)
	}
	if strings.Contains(front, "TextEdit") {
		t.Fatalf("TextEdit was raised to the front")
	}
}

// TestLiveDarwinSession runs the whole session loop over a pipe, as the mesh
// stream does, with audio, clipboard, input and a window move mid-stream.
func TestLiveDarwinSession(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to drive a real window")
	}
	if err := ensureAppKit(); err != nil {
		t.Fatal(err)
	}
	objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
	_ = exec.Command("open", "-a", "TextEdit").Run()
	time.Sleep(2 * time.Second)
	wins, _ := platformWindows()
	var target WindowInfo
	for _, w := range wins {
		if strings.Contains(strings.ToLower(w.BundleID), "textedit") {
			target = w
		}
	}
	if target.ID == "" {
		t.Skip("TextEdit window not found")
	}
	backend, err := newPlatformBackend()
	if err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		serveSession(ctx, server, backend, Request{Window: target.ID, FPS: 60, MaxWidth: 1600, Audio: true}.Normalized())
		close(done)
	}()
	frames := 0
	go func() {
		for {
			kind, _, err := ReadFrame(client)
			if err != nil {
				return
			}
			if kind == FrameVideo {
				frames++
			}
		}
	}()
	send := func(kind byte, v any) {
		raw, _ := json.Marshal(v)
		_ = WriteFrame(client, kind, raw)
	}
	time.Sleep(time.Second)
	for i := 0; i < 40; i++ {
		send(FrameInput, InputEvent{Type: "move", X: 0.3 + float64(i)/200, Y: 0.5})
		if i%10 == 0 {
			send(FrameInput, InputEvent{Type: "down", Button: 0, Down: true})
			send(FrameInput, InputEvent{Type: "up", Button: 0})
			send(FrameInput, InputEvent{Type: "text", Text: "a"})
		}
		if i == 20 {
			_ = exec.Command("osascript", "-e", `tell application "TextEdit" to set bounds of front window to {200, 200, 900, 760}`).Run()
			send(FrameConfig, map[string]any{"keyframe": true, "maxWidth": 1280})
		}
		time.Sleep(150 * time.Millisecond)
	}
	time.Sleep(3 * time.Second)
	cancel()
	client.Close()
	<-done
	t.Logf("frames=%d", frames)
}
