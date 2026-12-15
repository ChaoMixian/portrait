//go:build (darwin || linux) && !android && !ios

package tunhelper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// OpenDeviceFunc creates the OS TUN device, configures its address & route,
// and returns (tunFD, actualDeviceName, routeCleanupFunc, err).
type OpenDeviceFunc func(req OpenRequest) (fd int, device string, cleanup func(), err error)

// ServerOptions configures the privileged TUN helper Unix socket server.
type ServerOptions struct {
	SocketPath string
	// AllowedUID restricts connections to root (0) and this UID. A negative
	// value disables UID filtering (for local tests).
	AllowedUID int
	Version    string
	OpenDevice OpenDeviceFunc
}

// Serve listens on opts.SocketPath and services ping and open requests until
// ctx is canceled.
func Serve(ctx context.Context, opts ServerOptions) error {
	sockPath := strings.TrimSpace(opts.SocketPath)
	if sockPath == "" {
		sockPath = DefaultSocketPath()
	}
	if opts.OpenDevice == nil {
		return errors.New("tunhelper: OpenDevice callback is required")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o755); err != nil {
		return fmt.Errorf("tunhelper: create socket dir: %w", err)
	}
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("tunhelper: remove stale socket: %w", err)
	}

	addr := &net.UnixAddr{Name: sockPath, Net: "unix"}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		return fmt.Errorf("tunhelper: listen %s: %w", sockPath, err)
	}
	if opts.AllowedUID >= 0 && os.Geteuid() == 0 {
		_ = os.Chown(sockPath, opts.AllowedUID, 0)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return fmt.Errorf("tunhelper: chmod %s: %w", sockPath, err)
	}

	srv := &ipcServer{
		opts:     opts,
		sockPath: sockPath,
		active:   make(map[*activeLease]struct{}),
	}

	var wg sync.WaitGroup
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		srv.closeAll()
		_ = os.Remove(sockPath)
	}()

	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			continue
		}
		wg.Add(1)
		go func(c *net.UnixConn) {
			defer wg.Done()
			srv.handleConn(ctx, c)
		}(conn)
	}
	wg.Wait()
	return nil
}

type activeLease struct {
	conn    *net.UnixConn
	cleanup func()
	once    sync.Once
}

func (l *activeLease) release() {
	l.once.Do(func() {
		if l.cleanup != nil {
			l.cleanup()
		}
		if l.conn != nil {
			_ = l.conn.Close()
		}
	})
}

type ipcServer struct {
	opts     ServerOptions
	sockPath string
	sessions atomic.Int32
	mu       sync.Mutex
	active   map[*activeLease]struct{}
}

func (s *ipcServer) closeAll() {
	s.mu.Lock()
	leases := make([]*activeLease, 0, len(s.active))
	for l := range s.active {
		leases = append(leases, l)
	}
	s.mu.Unlock()
	for _, l := range leases {
		l.release()
	}
}

func (s *ipcServer) addLease(l *activeLease) {
	s.mu.Lock()
	s.active[l] = struct{}{}
	s.mu.Unlock()
	s.sessions.Add(1)
}

func (s *ipcServer) removeLease(l *activeLease) {
	s.mu.Lock()
	_, existed := s.active[l]
	delete(s.active, l)
	s.mu.Unlock()
	if existed {
		s.sessions.Add(-1)
	}
	l.release()
}

func (s *ipcServer) handleConn(ctx context.Context, conn *net.UnixConn) {
	defer conn.Close()

	if s.opts.AllowedUID >= 0 {
		uid, err := peerUID(conn)
		if err != nil {
			s.writeError(conn, "failed to verify peer identity")
			return
		}
		if uid != 0 && uid != s.opts.AllowedUID {
			s.writeError(conn, "unauthorized peer uid")
			return
		}
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(io.LimitReader(conn, 8192))
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	var req wireRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeError(conn, "invalid request JSON")
		return
	}

	switch req.Op {
	case "ping":
		s.writeResponse(conn, wireResponse{
			OK:       true,
			Version:  s.opts.Version,
			Sessions: int(s.sessions.Load()),
		}, nil)
	case "open":
		s.handleOpen(ctx, conn, req)
	default:
		s.writeError(conn, "unsupported operation")
	}
}

func (s *ipcServer) handleOpen(ctx context.Context, conn *net.UnixConn, raw wireRequest) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw.Prefix))
	if err != nil {
		s.writeError(conn, "invalid prefix: "+err.Error())
		return
	}
	selfAddr, err := netip.ParseAddr(strings.TrimSpace(raw.SelfAddr))
	if err != nil {
		s.writeError(conn, "invalid selfAddr: "+err.Error())
		return
	}
	openReq, err := ValidateOpenRequest(OpenRequest{
		Name:     raw.Name,
		Prefix:   prefix,
		SelfAddr: selfAddr,
		MTU:      raw.MTU,
	})
	if err != nil {
		s.writeError(conn, err.Error())
		return
	}

	fd, devName, cleanup, err := s.opts.OpenDevice(openReq)
	if err != nil {
		s.writeError(conn, err.Error())
		return
	}

	rights := unix.UnixRights(fd)
	writeErr := s.writeResponse(conn, wireResponse{
		OK:       true,
		Device:   devName,
		Prefix:   openReq.Prefix.String(),
		SelfAddr: openReq.SelfAddr.String(),
	}, rights)
	// Close helper's copy of the FD immediately so the kernel tears down the
	// TUN device as soon as the client closes its FD or exits.
	_ = unix.Close(fd)
	if writeErr != nil {
		if cleanup != nil {
			cleanup()
		}
		return
	}

	lease := &activeLease{conn: conn, cleanup: cleanup}
	s.addLease(lease)
	defer s.removeLease(lease)

	// Hold the control connection open until the client asks to close,
	// disconnects, or crashes.
	_ = conn.SetReadDeadline(time.Time{})
	buf := make([]byte, 256)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		n, rErr := conn.Read(buf)
		if rErr != nil {
			return
		}
		if n > 0 && strings.Contains(string(buf[:n]), `"close"`) {
			return
		}
	}
}

func (s *ipcServer) writeError(conn *net.UnixConn, msg string) {
	_ = s.writeResponse(conn, wireResponse{OK: false, Error: msg}, nil)
}

func (s *ipcServer) writeResponse(conn *net.UnixConn, resp wireResponse, oob []byte) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _, err = conn.WriteMsgUnix(raw, oob, nil)
	return err
}

// PingAt queries a Unix-socket TUN helper listening at sockPath.
func PingAt(ctx context.Context, sockPath string) (version string, sessions int, err error) {
	conn, err := dialUnix(ctx, sockPath)
	if err != nil {
		return "", 0, err
	}
	defer conn.Close()

	if err := writeJSONLine(conn, wireRequest{Op: "ping"}); err != nil {
		return "", 0, err
	}
	resp, fds, err := readResponse(conn)
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
	if err != nil {
		return "", 0, err
	}
	if !resp.OK {
		return "", 0, errors.New(resp.Error)
	}
	return resp.Version, resp.Sessions, nil
}

// OpenAt requests a configured TUN FD from the helper at sockPath.
func OpenAt(ctx context.Context, sockPath string, req OpenRequest) (*Session, error) {
	validated, err := ValidateOpenRequest(req)
	if err != nil {
		return nil, err
	}
	conn, err := dialUnix(ctx, sockPath)
	if err != nil {
		return nil, err
	}

	if err := writeJSONLine(conn, wireRequest{
		Op:       "open",
		Name:     validated.Name,
		Prefix:   validated.Prefix.String(),
		SelfAddr: validated.SelfAddr.String(),
		MTU:      validated.MTU,
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}

	resp, fds, err := readResponse(conn)
	if err != nil {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		_ = conn.Close()
		return nil, err
	}
	if !resp.OK {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		_ = conn.Close()
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "helper rejected TUN open request"
		}
		return nil, errors.New(msg)
	}
	if len(fds) != 1 {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		_ = conn.Close()
		return nil, fmt.Errorf("tunhelper: expected 1 TUN fd, got %d", len(fds))
	}
	tunFD := fds[0]
	unix.CloseOnExec(tunFD)

	session := &Session{
		Device:   resp.Device,
		Prefix:   validated.Prefix,
		SelfAddr: validated.SelfAddr,
		fd:       tunFD,
	}
	session.closeFn = func() error {
		session.mu.Lock()
		taken := session.fdTaken
		fd := session.fd
		session.fd = -1
		session.mu.Unlock()
		if !taken && fd >= 0 {
			_ = unix.Close(fd)
		}
		_ = conn.SetWriteDeadline(time.Now().Add(1 * time.Second))
		_, _ = conn.Write([]byte(`{"op":"close"}` + "\n"))
		return conn.Close()
	}
	return session, nil
}

func dialUnix(ctx context.Context, sockPath string) (*net.UnixConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	raw, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return nil, err
	}
	conn, ok := raw.(*net.UnixConn)
	if !ok {
		_ = raw.Close()
		return nil, errors.New("tunhelper: unexpected non-unix connection")
	}
	return conn, nil
}

func writeJSONLine(conn *net.UnixConn, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Write(raw)
	return err
}

func readResponse(conn *net.UnixConn) (wireResponse, []int, error) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace(4*4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return wireResponse{}, nil, err
	}
	var fds []int
	if oobn > 0 {
		scms, parseErr := unix.ParseSocketControlMessage(oob[:oobn])
		if parseErr != nil {
			return wireResponse{}, nil, parseErr
		}
		for _, scm := range scms {
			got, rErr := unix.ParseUnixRights(&scm)
			if rErr == nil {
				fds = append(fds, got...)
			}
		}
	}
	var resp wireResponse
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		return wireResponse{}, fds, fmt.Errorf("tunhelper: decode response: %w", err)
	}
	return resp, fds, nil
}
