// Package term serves shells and commands over mesh service streams.
//
// Wire protocol, after the overlay acknowledges the service request, both
// directions use frames of [type:1][length:2][payload]:
//   - client -> server: 0 input bytes; 1 resize [cols:2][rows:2] (PTY only);
//     3 end of input (closes the command's stdin in pipe mode).
//   - server -> client: 0 output (stdout, or the PTY); 4 stderr (pipe mode);
//     2 exit [code:4], always the last frame.
//
// A stream that ends without an exit frame lost its connection; closing the
// stream from the client ends the shell.
package term

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"sync"
)

// ServiceName is the overlay service name of the remote shell.
const ServiceName = "shell"

const (
	frameInput  byte = 0
	frameResize byte = 1
	frameExit   byte = 2
	frameEOF    byte = 3
	frameStderr byte = 4
	maxFrame         = 64 * 1024
)

// Request opens a shell with an initial window size.
type Request struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
	// Command runs through the login shell instead of an interactive
	// session; the session ends when it exits.
	Command string `json:"command,omitempty"`
	// Pipe runs Command without a terminal, like `ssh host cmd`: stdin,
	// stdout and stderr are separate byte-exact streams.
	Pipe bool `json:"pipe,omitempty"`
}

// ErrDisabled is returned when the node does not allow remote shells.
var ErrDisabled = errors.New("remote terminal is disabled on this node")

// Handler returns an overlay service handler that spawns a login shell.
func Handler(enabled func() bool) func(context.Context, json.RawMessage) (func(net.Conn), error) {
	return func(ctx context.Context, args json.RawMessage) (func(net.Conn), error) {
		if runtime.GOOS == "android" || runtime.GOOS == "ios" || (enabled != nil && !enabled()) {
			return nil, ErrDisabled
		}
		var req Request
		if len(args) > 0 && string(args) != "null" {
			if err := json.Unmarshal(args, &req); err != nil {
				return nil, fmt.Errorf("term: invalid request: %w", err)
			}
		}
		start := startPTY
		if req.Pipe {
			if req.Command == "" {
				return nil, errors.New("term: pipe mode needs a command")
			}
			start = startPipe
		}
		sess, err := start(req)
		if err != nil {
			return nil, err
		}
		return func(stream net.Conn) { sess.serve(ctx, stream) }, nil
	}
}

type session struct {
	stdin  io.WriteCloser
	stdout io.Reader
	stderr io.Reader // nil for a PTY, where both share stdout
	// eof ends the input: closes stdin for pipes, sends the terminal's EOF
	// sequence to a PTY.
	eof     func()
	closeIO func()
	resize  func(cols, rows uint16) error
	// wait kills the shell if it is still running and returns its exit code.
	wait func() int
}

func (s *session) serve(ctx context.Context, stream net.Conn) {
	out := &lockedWriter{w: stream}
	var copies sync.WaitGroup
	copyOut := func(src io.Reader, kind byte) {
		defer copies.Done()
		_, _ = io.Copy(frameWriter{out, kind}, src)
	}
	copies.Add(1)
	go copyOut(s.stdout, frameInput)
	if s.stderr != nil {
		copies.Add(1)
		go copyOut(s.stderr, frameStderr)
	}
	output := make(chan struct{})
	go func() {
		copies.Wait()
		close(output)
	}()
	input := make(chan struct{})
	go func() {
		defer close(input)
		_ = readFrames(stream, s)
	}()
	// The session ends when the shell exits, the client goes away, or the node
	// shuts down. Killing the shell (s.wait) is what unblocks a PTY read that
	// closing the master alone does not interrupt on every platform.
	select {
	case <-output:
		code := s.wait()
		_ = writeFrame(out, frameExit, binary.BigEndian.AppendUint32(nil, uint32(int32(code))))
		_ = stream.Close()
	case <-input:
		_ = stream.Close()
		s.wait()
	case <-ctx.Done():
		_ = stream.Close()
		s.wait()
	}
	s.closeIO()
	<-output
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// startPipe runs req.Command through the platform shell without a terminal.
func startPipe(req Request) (*session, error) {
	cmd := shellCommand(req.Command)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &session{
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
		eof:     func() { _ = stdin.Close() },
		closeIO: func() { _ = stdin.Close() },
		wait:    func() int { return waitExit(cmd) },
	}, nil
}

func waitExit(cmd *exec.Cmd) int {
	if cmd.Process != nil && cmd.ProcessState == nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	if cmd.ProcessState == nil {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}

type frameWriter struct {
	w    io.Writer
	kind byte
}

func (f frameWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxFrame-1 {
			chunk = chunk[:maxFrame-1]
		}
		if err := writeFrame(f.w, f.kind, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	frame := make([]byte, 3+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint16(frame[1:], uint16(len(payload)))
	copy(frame[3:], payload)
	_, err := w.Write(frame)
	return err
}

// ErrExited reports that the remote shell exited normally.
type ErrExited struct{ Code int }

func (e ErrExited) Error() string { return fmt.Sprintf("shell exited with code %d", e.Code) }

// ReadOutput returns the next chunk of shell output and whether it came from
// stderr. It returns ErrExited after the shell exits; any other error means
// the connection was lost.
func ReadOutput(r io.Reader, buf []byte) ([]byte, bool, error) {
	var header [3]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, false, err
		}
		size := int(binary.BigEndian.Uint16(header[1:]))
		if size > len(buf) {
			return nil, false, errors.New("term: frame too large")
		}
		payload := buf[:size]
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, false, err
		}
		switch header[0] {
		case frameInput:
			return payload, false, nil
		case frameStderr:
			return payload, true, nil
		case frameExit:
			code := 0
			if size == 4 {
				code = int(int32(binary.BigEndian.Uint32(payload)))
			}
			return nil, false, ErrExited{Code: code}
		}
	}
}

func readFrames(r io.Reader, s *session) error {
	var header [3]byte
	buf := make([]byte, maxFrame)
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint16(header[1:]))
		payload := buf[:size]
		if _, err := io.ReadFull(r, payload); err != nil {
			return err
		}
		switch header[0] {
		case frameInput:
			if _, err := s.stdin.Write(payload); err != nil && s.stderr == nil {
				return err
			}
		case frameEOF:
			s.eof()
		case frameResize:
			if size == 4 && s.resize != nil {
				_ = s.resize(binary.BigEndian.Uint16(payload[:2]), binary.BigEndian.Uint16(payload[2:]))
			}
		}
	}
}

// WriteInput frames terminal input for the remote shell.
func WriteInput(w io.Writer, data []byte) error {
	_, err := frameWriter{w, frameInput}.Write(data)
	return err
}

// WriteEOF signals the end of input to the remote command.
func WriteEOF(w io.Writer) error {
	return writeFrame(w, frameEOF, nil)
}

// MaxFrame is the largest payload ReadOutput can return.
const MaxFrame = maxFrame

// WriteResize frames a window size change for the remote shell.
func WriteResize(w io.Writer, cols, rows uint16) error {
	frame := []byte{frameResize, 0, 4, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(frame[3:], cols)
	binary.BigEndian.PutUint16(frame[5:], rows)
	_, err := w.Write(frame)
	return err
}
