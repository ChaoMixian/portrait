//go:build darwin && !android && !ios

package tunhelper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

const (
	sysprotoControl = 2
	utunOptIfname   = 2
	utunControlName = "com.apple.net.utun_control"
)

type ifAliasReq struct {
	Name    [unix.IFNAMSIZ]byte
	Addr    unix.RawSockaddrInet4
	Dstaddr unix.RawSockaddrInet4
	Mask    unix.RawSockaddrInet4
}

// DefaultSocketPath returns the macOS TUN helper Unix socket path.
func DefaultSocketPath() string { return DarwinSocketPath }

func InstalledBinaryPath() string { return DarwinBinaryPath }

// Supported reports whether this platform supports the privileged TUN helper service.
func Supported() bool { return true }

// CanInstallGUI reports whether GUI privilege elevation is available.
func CanInstallGUI() bool {
	_, err := exec.LookPath("osascript")
	return err == nil
}

// Running reports whether the macOS TUN helper LaunchDaemon is reachable.
func Running() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, _, err := PingAt(ctx, DarwinSocketPath)
	return err == nil
}

// StatusInfo returns installation and live status of the macOS TUN helper.
func StatusInfo() Status {
	st := Status{
		Supported:   true,
		ServiceName: Label,
		SocketPath:  DarwinSocketPath,
		BinaryPath:  DarwinBinaryPath,
	}
	if _, err := os.Stat(DarwinPlistPath); err == nil {
		if _, bErr := os.Stat(DarwinBinaryPath); bErr == nil {
			st.Installed = true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if ver, sessions, err := PingAt(ctx, DarwinSocketPath); err == nil {
		st.Running = true
		st.Version = ver
		st.ActiveSessions = sessions
	}
	return st
}

// Open requests a configured macOS utun FD from the running TUN helper.
func Open(ctx context.Context, req OpenRequest) (*Session, error) {
	return OpenAt(ctx, DarwinSocketPath, req)
}

// ServeDefault runs the macOS privileged TUN helper server on sockPath.
func ServeDefault(ctx context.Context, sockPath string, allowedUID int, version string) error {
	if strings.TrimSpace(sockPath) == "" {
		sockPath = DarwinSocketPath
	}
	return Serve(ctx, ServerOptions{
		SocketPath: sockPath,
		AllowedUID: allowedUID,
		Version:    version,
		OpenDevice: openDarwinUTUN,
	})
}

func openDarwinUTUN(req OpenRequest) (int, string, func(), error) {
	req, err := ValidateOpenRequest(req)
	if err != nil {
		return -1, "", nil, err
	}

	preferredUnit := uint32(0)
	if strings.HasPrefix(req.Name, "utun") {
		var idx int
		if _, scanErr := fmt.Sscanf(req.Name, "utun%d", &idx); scanErr == nil && idx >= 0 {
			preferredUnit = uint32(idx) + 1
		}
	}

	tunFD, err := connectUTUN(preferredUnit)
	if err != nil && preferredUnit != 0 && errors.Is(err, unix.EBUSY) {
		tunFD, err = connectUTUN(0)
	}
	if err != nil {
		return -1, "", nil, fmt.Errorf("tunhelper: open utun: %w", err)
	}

	actualName, err := unix.GetsockoptString(tunFD, sysprotoControl, utunOptIfname)
	if err != nil {
		_ = unix.Close(tunFD)
		return -1, "", nil, fmt.Errorf("tunhelper: query utun name: %w", err)
	}

	if err := configureUTUN(actualName, req.Prefix, req.SelfAddr, req.MTU); err != nil {
		_ = unix.Close(tunFD)
		return -1, "", nil, err
	}

	if err := addDarwinRoute(req.Prefix, req.SelfAddr); err != nil {
		_ = unix.Close(tunFD)
		return -1, "", nil, fmt.Errorf("tunhelper: add route %s: %w", req.Prefix, err)
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = deleteDarwinRoute(req.Prefix, req.SelfAddr)
		})
	}
	return tunFD, actualName, cleanup, nil
}

func connectUTUN(unit uint32) (int, error) {
	fd, err := unix.Socket(unix.AF_SYSTEM, unix.SOCK_DGRAM, sysprotoControl)
	if err != nil {
		return -1, os.NewSyscallError("socket(AF_SYSTEM)", err)
	}
	ctlInfo := &unix.CtlInfo{}
	copy(ctlInfo.Name[:], utunControlName)
	if err := unix.IoctlCtlInfo(fd, ctlInfo); err != nil {
		_ = unix.Close(fd)
		return -1, os.NewSyscallError("IoctlCtlInfo", err)
	}
	if err := unix.Connect(fd, &unix.SockaddrCtl{
		ID:   ctlInfo.Id,
		Unit: unit,
	}); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func configureUTUN(ifName string, prefix netip.Prefix, selfAddr netip.Addr, mtu uint32) error {
	if err := useSocket(unix.AF_INET, unix.SOCK_DGRAM, 0, func(sockFD int) error {
		var ifr unix.IfreqMTU
		copy(ifr.Name[:], ifName)
		ifr.MTU = int32(mtu)
		return unix.IoctlSetIfreqMTU(sockFD, &ifr)
	}); err != nil {
		return fmt.Errorf("tunhelper: set MTU on %s: %w", ifName, err)
	}

	maskIP := net.CIDRMask(prefix.Bits(), 32)
	var mask4 [4]byte
	copy(mask4[:], maskIP)
	ifReq := ifAliasReq{
		Addr: unix.RawSockaddrInet4{
			Len:    unix.SizeofSockaddrInet4,
			Family: unix.AF_INET,
			Addr:   selfAddr.As4(),
		},
		Dstaddr: unix.RawSockaddrInet4{
			Len:    unix.SizeofSockaddrInet4,
			Family: unix.AF_INET,
			Addr:   selfAddr.As4(),
		},
		Mask: unix.RawSockaddrInet4{
			Len:    unix.SizeofSockaddrInet4,
			Family: unix.AF_INET,
			Addr:   mask4,
		},
	}
	copy(ifReq.Name[:], ifName)
	if err := useSocket(unix.AF_INET, unix.SOCK_DGRAM, 0, func(sockFD int) error {
		if _, _, errno := unix.Syscall(
			syscall.SYS_IOCTL,
			uintptr(sockFD),
			uintptr(unix.SIOCAIFADDR),
			uintptr(unsafe.Pointer(&ifReq)),
		); errno != 0 {
			return os.NewSyscallError("SIOCAIFADDR", errno)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("tunhelper: assign IP %s on %s: %w", selfAddr, ifName, err)
	}
	return nil
}

func addDarwinRoute(destination netip.Prefix, gateway netip.Addr) error {
	err := execDarwinRoute(unix.RTM_ADD, destination, gateway)
	if errors.Is(err, unix.EEXIST) {
		_ = execDarwinRoute(unix.RTM_DELETE, destination, gateway)
		err = execDarwinRoute(unix.RTM_ADD, destination, gateway)
	}
	return err
}

func deleteDarwinRoute(destination netip.Prefix, gateway netip.Addr) error {
	err := execDarwinRoute(unix.RTM_DELETE, destination, gateway)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

func execDarwinRoute(rtmType int, destination netip.Prefix, gateway netip.Addr) error {
	flags := unix.RTF_STATIC | unix.RTF_GATEWAY
	if rtmType == unix.RTM_ADD {
		flags |= unix.RTF_UP
	}
	maskIP := net.CIDRMask(destination.Bits(), 32)
	var mask4 [4]byte
	copy(mask4[:], maskIP)

	msg := route.RouteMessage{
		Type:    rtmType,
		Version: unix.RTM_VERSION,
		Flags:   flags,
		Seq:     1,
		Addrs: []route.Addr{
			syscall.RTAX_DST:     &route.Inet4Addr{IP: destination.Addr().As4()},
			syscall.RTAX_NETMASK: &route.Inet4Addr{IP: mask4},
			syscall.RTAX_GATEWAY: &route.Inet4Addr{IP: gateway.As4()},
		},
	}
	raw, err := msg.Marshal()
	if err != nil {
		return err
	}
	return useSocket(unix.AF_ROUTE, unix.SOCK_RAW, 0, func(sockFD int) error {
		_, err := unix.Write(sockFD, raw)
		return err
	})
}

func useSocket(domain, typ, proto int, fn func(fd int) error) error {
	fd, err := unix.Socket(domain, typ, proto)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return fn(fd)
}

// LaunchDaemonPlist renders the macOS LaunchDaemon plist for the TUN helper.
func LaunchDaemonPlist(allowedUID int) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>tun-helper</string>
    <string>serve</string>
    <string>--socket</string>
    <string>%s</string>
    <string>--allowed-uid</string>
    <string>%d</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, Label, DarwinBinaryPath, DarwinSocketPath, allowedUID, DarwinLogPath, DarwinLogPath)
}

// InstallScript builds the root shell script that installs the macOS TUN helper
// LaunchDaemon, cleans up any legacy root `io.portrait.daemon`, and restores
// normal-user ownership of dataDir.
func InstallScript(exePath, dataDir string, uid, gid int) string {
	plist := LaunchDaemonPlist(uid)
	parts := []string{
		"set -e",
		fmt.Sprintf(`/bin/launchctl bootout system/%s >/dev/null 2>&1 || true`, shellQuote(LegacyDaemonLabel)),
		fmt.Sprintf(`/bin/launchctl remove %s >/dev/null 2>&1 || true`, shellQuote(LegacyDaemonLabel)),
		fmt.Sprintf(`/bin/launchctl bootout system/%s >/dev/null 2>&1 || true`, shellQuote(Label)),
		fmt.Sprintf(`/bin/launchctl unload -w %s >/dev/null 2>&1 || true`, shellQuote(DarwinPlistPath)),
	}
	if strings.TrimSpace(exePath) != "" {
		stopPattern := "^" + regexp.QuoteMeta(exePath) + " up"
		parts = append(parts, fmt.Sprintf(`/usr/bin/pkill -u 0 -f %s >/dev/null 2>&1 || true`, shellQuote(stopPattern)))
	}
	if strings.TrimSpace(dataDir) != "" && uid > 0 {
		parts = append(parts, fmt.Sprintf(`if [ -d %s ]; then /usr/sbin/chown -R %d:%d %s; fi`, shellQuote(dataDir), uid, gid, shellQuote(dataDir)))
	}
	parts = append(parts,
		fmt.Sprintf(`/usr/bin/install -d -m 755 -o root -g wheel %s`, shellQuote(filepath.Dir(DarwinBinaryPath))),
		fmt.Sprintf(`/usr/bin/install -m 755 -o root -g wheel %s %s`, shellQuote(exePath), shellQuote(DarwinBinaryPath)),
		fmt.Sprintf(`/usr/bin/codesign --force --sign - %s`, shellQuote(DarwinBinaryPath)),
		fmt.Sprintf(`cat <<'EOF' > %s`+"\n%sEOF", shellQuote(DarwinPlistPath), plist),
		fmt.Sprintf(`/usr/sbin/chown root:wheel %s && /bin/chmod 644 %s`, shellQuote(DarwinPlistPath), shellQuote(DarwinPlistPath)),
		fmt.Sprintf(`/bin/launchctl bootstrap system %s || /bin/launchctl load -w %s`, shellQuote(DarwinPlistPath), shellQuote(DarwinPlistPath)),
	)
	return strings.Join(parts, "\n") + "\n"
}

// UninstallScript builds the root shell script that removes the macOS TUN helper.
func UninstallScript() string {
	parts := []string{
		fmt.Sprintf(`/bin/launchctl bootout system/%s >/dev/null 2>&1 || true`, shellQuote(Label)),
		fmt.Sprintf(`/bin/launchctl unload -w %s >/dev/null 2>&1 || true`, shellQuote(DarwinPlistPath)),
		fmt.Sprintf(`/bin/launchctl bootout system/%s >/dev/null 2>&1 || true`, shellQuote(LegacyDaemonLabel)),
		fmt.Sprintf(`/bin/launchctl remove %s >/dev/null 2>&1 || true`, shellQuote(LegacyDaemonLabel)),
		fmt.Sprintf(`/bin/rm -f %s %s %s`, shellQuote(DarwinPlistPath), shellQuote(DarwinBinaryPath), shellQuote(DarwinSocketPath)),
	}
	return strings.Join(parts, "\n") + "\n"
}

// InstallGUI prompts once via macOS's native administrator dialog to install
// and start the persistent TUN helper LaunchDaemon.
func InstallGUI(exePath, dataDir string) error {
	if !CanInstallGUI() {
		return errors.New("osascript unavailable")
	}
	uid, gid := targetUserIDs(dataDir)
	if err := runAdminShell(InstallScript(exePath, dataDir, uid, gid)); err != nil {
		return err
	}
	return waitHelperReady(8 * time.Second)
}

// UninstallGUI prompts via macOS's native administrator dialog to stop and
// remove the TUN helper LaunchDaemon and binary.
func UninstallGUI() error {
	if !CanInstallGUI() {
		return errors.New("osascript unavailable")
	}
	return runAdminShell(UninstallScript())
}

// Start asks launchd to start the installed daemon. Starting a system daemon
// normally needs root, so StartGUI falls back to the administrator prompt.
func Start() error {
	return startDarwinService()
}

func StartDirect() error {
	return startDarwinService()
}

func StartGUI() error {
	if Running() {
		return nil
	}
	if err := Start(); err == nil {
		return nil
	}
	if err := runAdminShell(fmt.Sprintf("/bin/launchctl kickstart -k system/%s", shellQuote(Label))); err != nil {
		return err
	}
	return waitHelperReady(8 * time.Second)
}

func startDarwinService() error {
	if Running() {
		return nil
	}
	out, err := exec.Command("/bin/launchctl", "kickstart", "-k", "system/"+Label).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return waitHelperReady(8 * time.Second)
}

// InstallDirect installs the helper when the caller already has root privileges
// (e.g. `sudo portrait tun-helper install`), or falls back to GUI prompt.
func InstallDirect(exePath, dataDir, _ string) error {
	if os.Geteuid() != 0 {
		return InstallGUI(exePath, dataDir)
	}
	uid, gid := targetUserIDs(dataDir)
	out, err := exec.Command("/bin/sh", "-c", InstallScript(exePath, dataDir, uid, gid)).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return waitHelperReady(8 * time.Second)
}

// UninstallDirect removes the helper when already root, or prompts via GUI.
func UninstallDirect() error {
	if os.Geteuid() != 0 {
		return UninstallGUI()
	}
	out, err := exec.Command("/bin/sh", "-c", UninstallScript()).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func runAdminShell(shellCmd string) error {
	script := fmt.Sprintf(`do shell script %q with administrator privileges`, shellCmd)
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") {
			return ErrAuthCanceled
		}
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func waitHelperReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if Running() {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return ErrStartTimeout
}

func targetUserIDs(dataDir string) (uid, gid int) {
	if os.Geteuid() != 0 {
		return os.Getuid(), os.Getgid()
	}
	if s := strings.TrimSpace(os.Getenv("SUDO_UID")); s != "" {
		var u, g int
		if _, err := fmt.Sscanf(s, "%d", &u); err == nil && u > 0 {
			_, _ = fmt.Sscanf(strings.TrimSpace(os.Getenv("SUDO_GID")), "%d", &g)
			return u, g
		}
	}
	if strings.TrimSpace(dataDir) != "" {
		if info, err := os.Stat(dataDir); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid > 0 {
				return int(st.Uid), int(st.Gid)
			}
		}
	}
	return 0, 0
}
