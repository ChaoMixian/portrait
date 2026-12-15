//go:build windows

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

func TestWindowsPTYCommandRoundTrip(t *testing.T) {
	shell, err := findWindowsShell()
	if err != nil {
		t.Skip(err)
	}
	command := "echo portrait-windows-conpty-ok & exit /b 7"
	if shell.powershell {
		command = "Write-Output 'portrait-windows-conpty-ok'; exit 7"
	}
	assertWindowsPTY(t, Request{Cols: 90, Rows: 25, Command: command}, "portrait-windows-conpty-ok", 7)
}

func TestWindowsInteractiveShell(t *testing.T) {
	shell, err := findWindowsShell()
	if err != nil {
		t.Skip(err)
	}
	input := "echo portrait-windows-interactive-ok\r\nexit\r\n"
	if shell.powershell {
		input = "Write-Output 'portrait-windows-interactive-ok'\r\nexit\r\n"
	}
	assertWindowsPTY(t, Request{Cols: 90, Rows: 25}, "portrait-windows-interactive-ok", 0, []byte(input))
}

func assertWindowsPTY(t *testing.T, req Request, marker string, wantCode int, input ...[]byte) {
	t.Helper()
	args, _ := json.Marshal(req)
	open, err := Handler(nil)(context.Background(), args)
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	client, server := net.Pipe()
	go open(server)
	defer client.Close()

	for _, data := range input {
		if err := WriteInput(client, data); err != nil {
			t.Fatalf("input: %v", err)
		}
	}
	_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))
	var out bytes.Buffer
	buf := make([]byte, MaxFrame)
	for {
		chunk, _, err := ReadOutput(client, buf)
		out.Write(chunk)
		if err != nil {
			exited, ok := err.(ErrExited)
			if !ok || exited.Code != wantCode {
				t.Fatalf("want exit %d, got %v", wantCode, err)
			}
			break
		}
	}
	if !strings.Contains(out.String(), marker) {
		t.Fatalf("output = %q", out.String())
	}
}
