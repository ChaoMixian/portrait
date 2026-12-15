//go:build (darwin || linux) && !android && !ios

package tunhelper

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestUnixIPCFDPassingAndCleanup(t *testing.T) {
	dir, err := os.MkdirTemp("", "pt-th-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sockPath := filepath.Join(dir, "helper.sock")

	var cleaned atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	writerCh := make(chan *os.File, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ServerOptions{
			SocketPath: sockPath,
			AllowedUID: os.Getuid(),
			Version:    "test-1",
			OpenDevice: func(req OpenRequest) (int, string, func(), error) {
				r, w, pErr := os.Pipe()
				if pErr != nil {
					return -1, "", nil, pErr
				}
				fd, dupErr := unix.Dup(int(r.Fd()))
				_ = r.Close()
				if dupErr != nil {
					_ = w.Close()
					return -1, "", nil, dupErr
				}
				writerCh <- w
				return fd, "utun42", func() {
					cleaned.Add(1)
					_ = w.Close()
				}, nil
			},
		})
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	ver, sessions, err := PingAt(ctx, sockPath)
	if err != nil || ver != "test-1" || sessions != 0 {
		t.Fatalf("PingAt = (%q, %d, %v), want (test-1, 0, nil)", ver, sessions, err)
	}

	sess, err := OpenAt(ctx, sockPath, OpenRequest{
		Name:     "utun10",
		Prefix:   netip.MustParsePrefix("100.64.0.0/10"),
		SelfAddr: netip.MustParseAddr("100.77.94.57"),
		MTU:      1500,
	})
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}
	if sess.Device != "utun42" {
		t.Fatalf("Device = %q, want utun42", sess.Device)
	}

	fd := sess.TakeFD()
	if fd < 0 {
		t.Fatal("TakeFD returned invalid fd")
	}
	if sess.TakeFD() != -1 {
		t.Fatal("second TakeFD should return -1")
	}

	writerFile := <-writerCh
	if _, err := writerFile.Write([]byte("hello-tun")); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	rx := make([]byte, 16)
	n, err := unix.Read(fd, rx)
	if err != nil || string(rx[:n]) != "hello-tun" {
		t.Fatalf("read transferred fd = (%q, %v), want hello-tun", string(rx[:n]), err)
	}
	_ = unix.Close(fd)

	_, sessions, err = PingAt(ctx, sockPath)
	if err != nil || sessions != 1 {
		t.Fatalf("PingAt active = (%d, %v), want 1", sessions, err)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("session.Close: %v", err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && cleaned.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup count = %d, want 1", cleaned.Load())
	}

	_, sessions, err = PingAt(ctx, sockPath)
	if err != nil || sessions != 0 {
		t.Fatalf("PingAt after close = (%d, %v), want 0", sessions, err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve exit: %v", err)
	}
}

func TestUnixIPCRejectsUnauthorizedUID(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root is always authorized")
	}
	dir, err := os.MkdirTemp("", "pt-th-auth-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sockPath := filepath.Join(dir, "helper.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = Serve(ctx, ServerOptions{
			SocketPath: sockPath,
			AllowedUID: os.Getuid() + 1,
			Version:    "test-auth",
			OpenDevice: func(req OpenRequest) (int, string, func(), error) {
				t.Error("OpenDevice must not run for unauthorized UID")
				return -1, "", nil, nil
			},
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if _, _, err := PingAt(ctx, sockPath); err == nil {
		t.Fatal("expected unauthorized UID to be rejected")
	}
}
