//go:build !windows

package term

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

func TestShellRoundTrip(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	args, _ := json.Marshal(Request{Cols: 100, Rows: 30})
	open, err := Handler(func() bool { return true })(context.Background(), args)
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	client, server := net.Pipe()
	go open(server)
	defer client.Close()

	if err := WriteResize(client, 120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := WriteInput(client, []byte("echo portrait-$((40+2)); stty size; exit\n")); err != nil {
		t.Fatalf("input: %v", err)
	}
	var out bytes.Buffer
	buf := make([]byte, MaxFrame)
	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	var exitErr error
	for {
		chunk, err := ReadOutput(client, buf)
		out.Write(chunk)
		if err != nil {
			exitErr = err
			break
		}
	}
	if !strings.Contains(out.String(), "portrait-42") || !strings.Contains(out.String(), "40 120") {
		t.Fatalf("unexpected shell output: %q", out.String())
	}
	if exited, ok := exitErr.(ErrExited); !ok || exited.Code != 0 {
		t.Fatalf("shell exit should be announced, got %v", exitErr)
	}
}

func TestDisabledShellIsRejected(t *testing.T) {
	if _, err := Handler(func() bool { return false })(context.Background(), nil); err != ErrDisabled {
		t.Fatalf("err = %v, want ErrDisabled", err)
	}
}

func TestCommandModeReportsExitCode(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	args, _ := json.Marshal(Request{Command: "echo one-shot; exit 7"})
	open, err := Handler(nil)(context.Background(), args)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	client, server := net.Pipe()
	go open(server)
	defer client.Close()
	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	var out bytes.Buffer
	buf := make([]byte, MaxFrame)
	for {
		chunk, err := ReadOutput(client, buf)
		out.Write(chunk)
		if err != nil {
			exited, ok := err.(ErrExited)
			if !ok || exited.Code != 7 {
				t.Fatalf("want exit 7, got %v", err)
			}
			break
		}
	}
	if !strings.Contains(out.String(), "one-shot") {
		t.Fatalf("output = %q", out.String())
	}
}
