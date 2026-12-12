// Package cli talks to a running Portrait node over its local control socket.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/gorilla/websocket"

	"portrait/internal/topology"
)

// ErrNotRunning means no node is serving the control socket.
var ErrNotRunning = errors.New("portrait is not running")

// Client is a LocalAPI client bound to one node's control socket.
type Client struct {
	socket string
	http   *http.Client
}

// New returns a client for the control socket at path.
func New(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}
	return &Client{
		socket: socket,
		http:   &http.Client{Transport: &http.Transport{DialContext: dial}, Timeout: 30 * time.Second},
	}
}

func (c *Client) check() error {
	if _, err := os.Stat(c.socket); err != nil {
		return fmt.Errorf("%w (no control socket at %s); start it with `portrait up`", ErrNotRunning, c.socket)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	if err := c.check(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://portrait"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotRunning, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("request failed: %s", resp.Status)
	}
	return json.Unmarshal(raw, out)
}

// Snapshot returns the node's current view of the network.
func (c *Client) Snapshot(ctx context.Context) (topology.Snapshot, error) {
	var snap topology.Snapshot
	err := c.get(ctx, "/api/topology", &snap)
	return snap, err
}

// TUNState returns the local node's TUN toggle and privilege state.
func (c *Client) TUNState(ctx context.Context) (topology.TUNState, error) {
	var state topology.TUNState
	err := c.get(ctx, "/api/tun", &state)
	return state, err
}

// SetTUNEnabled toggles the local node's TUN interface at runtime.
func (c *Client) SetTUNEnabled(ctx context.Context, enabled bool) (topology.TUNState, error) {
	var state topology.TUNState
	if err := c.check(); err != nil {
		return state, err
	}
	body, err := json.Marshal(map[string]bool{"enabled": enabled})
	if err != nil {
		return state, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://portrait/api/tun", bytes.NewReader(body))
	if err != nil {
		return state, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return state, fmt.Errorf("%w: %v", ErrNotRunning, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return state, err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return state, errors.New(e.Error)
		}
		return state, fmt.Errorf("request failed: %s", resp.Status)
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}

// ShellOptions selects what runs on the remote machine.
type ShellOptions struct {
	Cols, Rows int
	// Command runs through the login shell; empty opens an interactive shell.
	Command string
	// Pipe runs Command without a terminal; output messages then start with
	// a stream byte (1 stdout, 2 stderr).
	Pipe bool
}

// Shell opens a shell or command on nodeID. Binary messages carry terminal
// bytes; send text {"type":"resize","cols":N,"rows":N} to resize and
// {"type":"eof"} to end input. A normal close carries "exited <code>".
func (c *Client) Shell(ctx context.Context, nodeID string, opts ShellOptions) (*websocket.Conn, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", c.socket)
		},
		HandshakeTimeout: 10 * time.Second,
	}
	q := url.Values{"node": {nodeID}, "cols": {strconv.Itoa(opts.Cols)}, "rows": {strconv.Itoa(opts.Rows)}}
	if opts.Command != "" {
		q.Set("cmd", opts.Command)
	}
	if opts.Pipe {
		q.Set("pipe", "1")
	}
	conn, resp, err := dialer.DialContext(ctx, "ws://portrait/ws/term?"+q.Encode(), nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("open shell: %s", resp.Status)
		}
		return nil, fmt.Errorf("%w: %v", ErrNotRunning, err)
	}
	return conn, nil
}
