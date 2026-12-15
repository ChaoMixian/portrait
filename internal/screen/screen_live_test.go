//go:build !android && !ios

package screen

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLiveScreenCapture is an opt-in hardware check. It writes Annex-B video
// that ffprobe or a browser can decode.
func TestLiveScreenCapture(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") == "" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to capture the host display")
	}
	b, err := newPlatformBackend()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	req := Request{Codec: "auto", FPS: 60, MaxWidth: 1280, Bitrate: 8000}.Normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out []byte
	var codec string
	for len(out) < 200_000 {
		select {
		case <-ctx.Done():
			t.Fatalf("captured %d bytes of %q: %v", len(out), codec, ctx.Err())
		default:
		}
		frame, err := b.Capture(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		codec = frame.Codec
		out = append(out, frame.Data...)
		time.Sleep(8 * time.Millisecond)
	}
	path := filepath.Join(t.TempDir(), "screen.bin")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("backend=%s codec=%s bytes=%d path=%s", b.Name(), codec, len(out), path)
}
