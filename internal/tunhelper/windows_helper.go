//go:build windows

package tunhelper

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/logger"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type windowsRuntimeFile struct {
	Addr    string `json:"addr"`
	Token   string `json:"token"`
	Version string `json:"version,omitempty"`
}

func windowsProgramDataDir() string {
	base := strings.TrimSpace(os.Getenv("ProgramData"))
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Portrait")
}

func windowsBinaryPath() string {
	return filepath.Join(windowsProgramDataDir(), "portrait-tun-helper.exe")
}
func windowsRuntimePath() string { return filepath.Join(windowsProgramDataDir(), "tun-helper.json") }

func InstalledBinaryPath() string { return windowsBinaryPath() }

// DefaultSocketPath returns the Windows TUN helper runtime metadata path.
func DefaultSocketPath() string { return windowsRuntimePath() }

// Supported reports whether this platform supports the privileged TUN helper service.
func Supported() bool { return true }

// CanInstallGUI reports whether UAC elevation via PowerShell is available.
func CanInstallGUI() bool {
	_, err := exec.LookPath("powershell")
	return err == nil
}

// Running reports whether the Windows PortraitTunHelper service is reachable.
func Running() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, _, err := pingWindows(ctx)
	return err == nil
}

// StatusInfo returns installation and live status of the Windows TUN helper service.
func StatusInfo() Status {
	st := Status{
		Supported:   true,
		ServiceName: WindowsServiceName,
		SocketPath:  windowsRuntimePath(),
		BinaryPath:  windowsBinaryPath(),
	}
	if installed, known := windowsServiceRegistered(); known {
		st.Installed = installed
	} else if _, err := os.Stat(windowsBinaryPath()); err == nil {
		// SCM inspection was denied; a readable payload is the best evidence left.
		st.Installed = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if ver, sessions, err := pingWindows(ctx); err == nil {
		st.Running = true
		st.Version = ver
		st.ActiveSessions = sessions
	}
	return st
}

func windowsServiceRegistered() (installed, known bool) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, false
	}
	defer windows.CloseServiceHandle(scm)

	name, err := windows.UTF16PtrFromString(WindowsServiceName)
	if err != nil {
		return false, false
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if err == nil {
		_ = windows.CloseServiceHandle(h)
		return true, true
	}
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, true
	}
	return false, false
}

func readWindowsRuntime() (windowsRuntimeFile, error) {
	raw, err := os.ReadFile(windowsRuntimePath())
	if err != nil {
		return windowsRuntimeFile{}, err
	}
	var rt windowsRuntimeFile
	if err := json.Unmarshal(raw, &rt); err != nil {
		return windowsRuntimeFile{}, err
	}
	if strings.TrimSpace(rt.Addr) == "" || strings.TrimSpace(rt.Token) == "" {
		return windowsRuntimeFile{}, errors.New("tunhelper: incomplete runtime state")
	}
	return rt, nil
}

func pingWindows(ctx context.Context) (string, int, error) {
	rt, err := readWindowsRuntime()
	if err != nil {
		return "", 0, err
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", rt.Addr)
	if err != nil {
		return "", 0, err
	}
	defer conn.Close()

	raw, _ := json.Marshal(wireRequest{Op: "ping", Token: rt.Token})
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(raw); err != nil {
		return "", 0, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, 4096)).ReadBytes('\n')
	if err != nil {
		return "", 0, err
	}
	var resp wireResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return "", 0, err
	}
	if !resp.OK {
		return "", 0, errors.New(resp.Error)
	}
	return resp.Version, resp.Sessions, nil
}

// Open requests a Wintun packet-stream session from the Windows PortraitTunHelper service.
func Open(ctx context.Context, req OpenRequest) (*Session, error) {
	validated, err := ValidateOpenRequest(req)
	if err != nil {
		return nil, err
	}
	rt, err := readWindowsRuntime()
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", rt.Addr)
	if err != nil {
		return nil, err
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	raw, _ := json.Marshal(wireRequest{
		Op:       "open",
		Token:    rt.Token,
		Name:     validated.Name,
		Prefix:   validated.Prefix.String(),
		SelfAddr: validated.SelfAddr.String(),
		MTU:      validated.MTU,
	})
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write(raw); err != nil {
		_ = conn.Close()
		return nil, err
	}

	reader := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	line, err := reader.ReadBytes('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})

	var resp wireResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !resp.OK {
		_ = conn.Close()
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return nil, errors.New("tunhelper: helper rejected open request")
	}

	buffered := &bufferedConn{Reader: reader, Conn: conn}
	ps := NewPacketStream(buffered)
	return &Session{
		Device:   resp.Device,
		Prefix:   validated.Prefix,
		SelfAddr: validated.SelfAddr,
		Stream:   ps,
		fd:       -1,
		closeFn:  ps.Close,
	}, nil
}

type bufferedConn struct {
	io.Reader
	net.Conn
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.Reader.Read(p) }

// ServeDefault runs the Windows TUN helper either under Windows SCM (when
// started as a Windows Service) or interactively until ctx is canceled.
func ServeDefault(ctx context.Context, _ string, _ int, version string) error {
	isSvc, err := svc.IsWindowsService()
	if err == nil && isSvc {
		return svc.Run(WindowsServiceName, &windowsService{version: version})
	}
	return serveWindowsLoopback(ctx, version)
}

type windowsService struct {
	version string
}

func (s *windowsService) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveWindowsLoopback(ctx, s.version)
	}()
	changes <- svc.Status{State: svc.Running, Accepts: accepts}

	for {
		select {
		case <-done:
			cancel()
			changes <- svc.Status{State: svc.StopPending}
			return false, 0
		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				changes <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}

func serveWindowsLoopback(ctx context.Context, version string) error {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return err
	}
	token := hex.EncodeToString(tokenBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()

	if err := os.MkdirAll(windowsProgramDataDir(), 0o755); err != nil {
		return err
	}
	rtBytes, _ := json.Marshal(windowsRuntimeFile{
		Addr:    ln.Addr().String(),
		Token:   token,
		Version: version,
	})
	if err := os.WriteFile(windowsRuntimePath(), rtBytes, 0o600); err != nil {
		return err
	}
	defer os.Remove(windowsRuntimePath())

	var sessions atomic.Int32
	var wg sync.WaitGroup
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			continue
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			handleWindowsConn(ctx, c, token, version, &sessions)
		}(conn)
	}
	wg.Wait()
	return nil
}

func handleWindowsConn(ctx context.Context, conn net.Conn, token, version string, sessions *atomic.Int32) {
	defer conn.Close()
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}
	reader := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	var req wireRequest
	if err := json.Unmarshal(line, &req); err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: "invalid request JSON"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
		writeWinResp(conn, wireResponse{OK: false, Error: "unauthorized"})
		return
	}
	switch req.Op {
	case "ping":
		writeWinResp(conn, wireResponse{OK: true, Version: version, Sessions: int(sessions.Load())})
		return
	case "open":
	default:
		writeWinResp(conn, wireResponse{OK: false, Error: "unsupported operation"})
		return
	}

	prefix, err := netip.ParsePrefix(strings.TrimSpace(req.Prefix))
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: "invalid prefix"})
		return
	}
	selfAddr, err := netip.ParseAddr(strings.TrimSpace(req.SelfAddr))
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: "invalid selfAddr"})
		return
	}
	openReq, err := ValidateOpenRequest(OpenRequest{
		Name:     req.Name,
		Prefix:   prefix,
		SelfAddr: selfAddr,
		MTU:      req.MTU,
	})
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	if openReq.Name == "" {
		openReq.Name = "Portrait"
	}

	netMon, err := tun.NewNetworkUpdateMonitor(logger.NOP())
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	ifFinder := control.NewDefaultInterfaceFinder()
	ifMon, err := tun.NewDefaultInterfaceMonitor(netMon, logger.NOP(), tun.DefaultInterfaceMonitorOptions{
		InterfaceFinder: ifFinder,
	})
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	if err := netMon.Start(); err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	defer netMon.Close()
	if err := ifMon.Start(); err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	defer ifMon.Close()

	winTun, err := tun.New(tun.Options{
		Name:                 openReq.Name,
		Inet4Address:         []netip.Prefix{netip.PrefixFrom(openReq.SelfAddr, openReq.Prefix.Bits())},
		MTU:                  openReq.MTU,
		AutoRoute:            true,
		Inet4RouteAddress:    []netip.Prefix{openReq.Prefix},
		DNSMode:              tun.DNSModeDisabled,
		EXP_DisableDNSHijack: true,
		InterfaceFinder:      ifFinder,
		InterfaceMonitor:     ifMon,
	})
	if err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	defer winTun.Close()
	if err := winTun.Start(); err != nil {
		writeWinResp(conn, wireResponse{OK: false, Error: err.Error()})
		return
	}
	devName := openReq.Name
	if actual, nErr := winTun.Name(); nErr == nil && actual != "" {
		devName = actual
	}

	_ = conn.SetDeadline(time.Time{})
	if err := writeWinResp(conn, wireResponse{
		OK:       true,
		Device:   devName,
		Prefix:   openReq.Prefix.String(),
		SelfAddr: openReq.SelfAddr.String(),
	}); err != nil {
		return
	}

	sessions.Add(1)
	defer sessions.Add(-1)

	ps := NewPacketStream(&bufferedConn{Reader: reader, Conn: conn})
	stopCtx, stopCancel := context.WithCancel(ctx)
	defer stopCancel()
	go func() {
		<-stopCtx.Done()
		_ = conn.Close()
		_ = winTun.Close()
	}()

	// Pump packets from Wintun -> client.
	var pumpWG sync.WaitGroup
	pumpWG.Add(1)
	go func() {
		defer pumpWG.Done()
		defer stopCancel()
		for {
			pkt, release, rErr := winTun.ReadPacket()
			if rErr != nil {
				return
			}
			_, wErr := ps.WritePacket(pkt)
			release()
			if wErr != nil {
				return
			}
		}
	}()

	// Pump packets from client -> Wintun.
	buf := make([]byte, int(openReq.MTU)+128)
	for {
		n, rErr := ps.ReadPacket(buf)
		if rErr != nil {
			if errors.Is(rErr, io.ErrShortBuffer) {
				continue
			}
			break
		}
		if n > 0 {
			if _, wErr := winTun.Write(buf[:n]); wErr != nil {
				break
			}
		}
	}
	stopCancel()
	pumpWG.Wait()
}

func writeWinResp(conn net.Conn, resp wireResponse) error {
	raw, _ := json.Marshal(resp)
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := conn.Write(raw)
	return err
}

func currentWindowsUserSID() string {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return ""
	}
	return user.User.Sid.String()
}

// InstallGUI triggers a single UAC prompt to install and start the PortraitTunHelper Windows Service.
func InstallGUI(exePath, dataDir string) error {
	args := []string{"tun-helper", "install"}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if sid := currentWindowsUserSID(); sid != "" {
		args = append(args, "--user-sid", sid)
	}
	if err := runWindowsElevatedWait(exePath, args); err != nil {
		return err
	}
	return waitHelperReady(10 * time.Second)
}

// UninstallGUI triggers a single UAC prompt to stop and remove the PortraitTunHelper Windows Service.
func UninstallGUI() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return runWindowsElevatedWait(exe, []string{"tun-helper", "uninstall"})
}

// Start starts the installed service without elevation when the service DACL
// allows it. StartGUI retries through UAC when Windows denies that start.
func Start() error {
	return startWindowsService()
}

func StartDirect() error {
	return startWindowsService()
}

func StartGUI() error {
	if Running() {
		return nil
	}
	if err := Start(); err == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := runWindowsElevatedWait(exe, []string{"tun-helper", "start"}); err != nil {
		return err
	}
	return waitHelperReady(10 * time.Second)
}

func startWindowsService() error {
	if Running() {
		return nil
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("tunhelper: open SCM: %w", err)
	}
	defer windows.CloseServiceHandle(scm)

	name, err := windows.UTF16PtrFromString(WindowsServiceName)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS|windows.SERVICE_INTERROGATE)
	if err != nil {
		return fmt.Errorf("tunhelper: open service: %w", err)
	}
	defer windows.CloseServiceHandle(h)

	if err := windows.StartService(h, 0, nil); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("tunhelper: start service: %w", err)
	}
	if err := waitWindowsServiceRunning(h, 10*time.Second); err != nil {
		return err
	}
	return waitHelperReady(10 * time.Second)
}

func waitWindowsServiceRunning(svc windows.Handle, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var status windows.SERVICE_STATUS
	for time.Now().Before(deadline) {
		if err := windows.QueryServiceStatus(svc, &status); err != nil {
			return fmt.Errorf("tunhelper: query service: %w", err)
		}
		if status.CurrentState == windows.SERVICE_RUNNING {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return ErrStartTimeout
}

func runWindowsElevatedWait(exePath string, args []string) error {
	quotedArgs := make([]string, len(args))
	for i, arg := range args {
		quotedArgs[i] = `'` + strings.ReplaceAll(arg, `'`, `''`) + `'`
	}
	psScript := fmt.Sprintf(
		`$p = Start-Process -Verb RunAs -PassThru -Wait -WindowStyle Hidden -FilePath '%s' -ArgumentList @(%s); exit $p.ExitCode`,
		strings.ReplaceAll(exePath, `'`, `''`),
		strings.Join(quotedArgs, ","),
	)
	out, err := exec.Command("powershell", "-NoProfile", "-Command", psScript).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "canceled by the user") {
			return ErrAuthCanceled
		}
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// InstallDirect installs and starts the PortraitTunHelper Windows Service (requires Administrator).
func InstallDirect(exePath, dataDir, userSID string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return InstallGUI(exePath, dataDir)
	}
	dir := windowsProgramDataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Lock ProgramData\Portrait ACL to SYSTEM, Administrators, and the installing user.
	icaclsArgs := []string{dir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "/grant:r", "*S-1-5-32-544:(OI)(CI)F"}
	if strings.TrimSpace(userSID) != "" {
		icaclsArgs = append(icaclsArgs, "/grant:r", "*"+strings.TrimSpace(userSID)+":(OI)(CI)RX")
	}
	_ = exec.Command("icacls", icaclsArgs...).Run()

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("tunhelper: open SCM: %w", err)
	}
	defer m.Disconnect()

	if existing, oErr := m.OpenService(WindowsServiceName); oErr == nil {
		_, _ = existing.Control(svc.Stop)
		time.Sleep(800 * time.Millisecond)
		_ = existing.Delete()
		_ = existing.Close()
		time.Sleep(500 * time.Millisecond)
	}

	raw, err := os.ReadFile(exePath)
	if err != nil {
		return fmt.Errorf("tunhelper: read binary: %w", err)
	}
	dst := windowsBinaryPath()
	if err := os.WriteFile(dst, raw, 0o755); err != nil {
		return fmt.Errorf("tunhelper: install binary: %w", err)
	}

	s, err := m.CreateService(WindowsServiceName, dst, mgr.Config{
		DisplayName: "Portrait TUN Helper",
		Description: "Manages the Portrait mesh virtual network adapter without requiring the main app to run as Administrator.",
		StartType:   mgr.StartAutomatic,
	}, "tun-helper", "serve")
	if err != nil {
		return fmt.Errorf("tunhelper: create service: %w", err)
	}
	defer s.Close()

	if err := configureWindowsServiceRecovery(s); err != nil {
		return fmt.Errorf("tunhelper: configure service recovery: %w", err)
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("tunhelper: start service: %w", err)
	}
	return waitHelperReady(10 * time.Second)
}

func configureWindowsServiceRecovery(s *mgr.Service) error {
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	if err := s.SetRecoveryActions(actions, 24*60*60); err != nil {
		return err
	}
	return s.SetRecoveryActionsOnNonCrashFailures(true)
}

// UninstallDirect stops and removes the PortraitTunHelper Windows Service.
func UninstallDirect() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return UninstallGUI()
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("tunhelper: open SCM: %w", err)
	}
	defer m.Disconnect()

	if s, oErr := m.OpenService(WindowsServiceName); oErr == nil {
		_, _ = s.Control(svc.Stop)
		time.Sleep(800 * time.Millisecond)
		_ = s.Delete()
		_ = s.Close()
	}
	_ = os.Remove(windowsRuntimePath())
	_ = os.Remove(windowsBinaryPath())
	return nil
}

func waitHelperReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if Running() {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return ErrStartTimeout
}
