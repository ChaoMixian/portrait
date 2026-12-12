// Package term serves interactive shells over mesh service streams.
//
// Wire protocol, after the overlay acknowledges the service request:
//   - server -> client: raw terminal output bytes.
//   - client -> server: frames of [type:1][length:2][payload], where type 0 is
//     input bytes and type 1 is a resize with payload [cols:2][rows:2].
//
// Closing the stream ends the shell.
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
	maxFrame         = 64 * 1024
)

// Request opens a shell with an initial window size.
type Request struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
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
	wait   func()
}

func (s *session) serve(ctx context.Context, stream net.Conn) {
	output := make(chan struct{})
	go func() {
		defer close(output)
		_, _ = io.Copy(stream, s.pty)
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
	case <-input:
	case <-ctx.Done():
	}
	_ = stream.Close()
	s.wait()
	_ = s.pty.Close()
	<-output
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
	for len(data) > 0 {
		chunk := data
		if len(chunk) > maxFrame-1 {
			chunk = chunk[:maxFrame-1]
		}
		frame := make([]byte, 3+len(chunk))
		frame[0] = frameInput
		binary.BigEndian.PutUint16(frame[1:], uint16(len(chunk)))
		copy(frame[3:], chunk)
		if _, err := w.Write(frame); err != nil {
			return err
		}
		data = data[len(chunk):]
	}
	return nil
}

// WriteResize frames a window size change for the remote shell.
func WriteResize(w io.Writer, cols, rows uint16) error {
	frame := []byte{frameResize, 0, 4, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(frame[3:], cols)
	binary.BigEndian.PutUint16(frame[5:], rows)
	_, err := w.Write(frame)
	return err
}
