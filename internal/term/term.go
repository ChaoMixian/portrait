// Package term serves interactive shells over mesh service streams.
//
// Wire protocol, after the overlay acknowledges the service request, both
// directions use frames of [type:1][length:2][payload]:
//   - client -> server: type 0 is input bytes, type 1 is a resize with payload
//     [cols:2][rows:2].
//   - server -> client: type 0 is terminal output, type 2 announces that the
//     shell exited with payload [code:4] and is always the last frame.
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
)

// ServiceName is the overlay service name of the remote shell.
const ServiceName = "shell"

const (
	frameInput  byte = 0
	frameResize byte = 1
	frameExit   byte = 2
	maxFrame         = 64 * 1024
)

// Request opens a shell with an initial window size.
type Request struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
	// Command runs through the login shell instead of an interactive
	// session; the session ends when it exits.
	Command string `json:"command,omitempty"`
}

// ErrDisabled is returned when the node does not allow remote shells.
var ErrDisabled = errors.New("remote terminal is disabled on this node")

// Handler returns an overlay service handler that spawns a login shell.
func Handler(enabled func() bool) func(context.Context, json.RawMessage) (func(net.Conn), error) {
	return func(ctx context.Context, args json.RawMessage) (func(net.Conn), error) {
		if enabled != nil && !enabled() {
			return nil, ErrDisabled
		}
		var req Request
		if len(args) > 0 && string(args) != "null" {
			if err := json.Unmarshal(args, &req); err != nil {
				return nil, fmt.Errorf("term: invalid request: %w", err)
			}
		}
		sess, err := start(req)
		if err != nil {
			return nil, err
		}
		return func(stream net.Conn) { sess.serve(ctx, stream) }, nil
	}
}

type session struct {
	pty    io.ReadWriteCloser
	resize func(cols, rows uint16) error
	// wait kills the shell if it is still running and returns its exit code.
	wait func() int
}

func (s *session) serve(ctx context.Context, stream net.Conn) {
	output := make(chan struct{})
	go func() {
		defer close(output)
		_, _ = io.Copy(frameWriter{stream}, s.pty)
	}()
	input := make(chan struct{})
	go func() {
		defer close(input)
		_ = readFrames(stream, s.pty, s.resize)
	}()
	// The session ends when the shell exits, the client goes away, or the node
	// shuts down. Killing the shell (s.wait) is what unblocks a PTY read that
	// closing the master alone does not interrupt on every platform.
	select {
	case <-output:
		code := s.wait()
		_ = writeFrame(stream, frameExit, binary.BigEndian.AppendUint32(nil, uint32(int32(code))))
		_ = stream.Close()
	case <-input:
		_ = stream.Close()
		s.wait()
	case <-ctx.Done():
		_ = stream.Close()
		s.wait()
	}
	_ = s.pty.Close()
	<-output
}

type frameWriter struct{ w io.Writer }

func (f frameWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxFrame-1 {
			chunk = chunk[:maxFrame-1]
		}
		if err := writeFrame(f.w, frameInput, chunk); err != nil {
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

// ReadOutput returns the next chunk of shell output. It returns ErrExited
// after the shell exits; any other error means the connection was lost.
func ReadOutput(r io.Reader, buf []byte) ([]byte, error) {
	var header [3]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		size := int(binary.BigEndian.Uint16(header[1:]))
		if size > len(buf) {
			return nil, errors.New("term: frame too large")
		}
		payload := buf[:size]
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, err
		}
		switch header[0] {
		case frameInput:
			return payload, nil
		case frameExit:
			code := 0
			if size == 4 {
				code = int(int32(binary.BigEndian.Uint32(payload)))
			}
			return nil, ErrExited{Code: code}
		}
	}
}

func readFrames(r io.Reader, input io.Writer, resize func(cols, rows uint16) error) error {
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
			if _, err := input.Write(payload); err != nil {
				return err
			}
		case frameResize:
			if size == 4 && resize != nil {
				_ = resize(binary.BigEndian.Uint16(payload[:2]), binary.BigEndian.Uint16(payload[2:]))
			}
		}
	}
}

// WriteInput frames terminal input for the remote shell.
func WriteInput(w io.Writer, data []byte) error {
	_, err := frameWriter{w}.Write(data)
	return err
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
