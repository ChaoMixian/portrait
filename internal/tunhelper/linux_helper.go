//go:build (linux) && !android && !ios

package tunhelper

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/sagernet/netlink"
	"golang.org/x/sys/unix"
)

// DefaultSocketPath returns the Linux TUN helper Unix socket path.
func DefaultSocketPath() string { return LinuxSocketPath }

func InstalledBinaryPath() string { return LinuxBinaryPath }

// Supported reports whether this platform supports the privileged TUN helper service.
func Supported() bool { return true }

// CanInstallGUI reports whether PolicyKit GUI elevation (`pkexec`) and systemd are available.
func CanInstallGUI() bool {
	if _, err := exec.LookPath("pkexec"); err != nil {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// Running reports whether the Linux TUN helper service is reachable.
func Running() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, _, err := PingAt(ctx, LinuxSocketPath)
	return err == nil
}

// StatusInfo returns installation and live status of the Linux TUN helper service.
func StatusInfo() Status {
	st := Status{
		Supported:   true,
		ServiceName: LinuxServiceName,
		SocketPath:  LinuxSocketPath,
		BinaryPath:  LinuxBinaryPath,
	}
	if _, err := os.Stat(LinuxUnitPath); err == nil {
		if _, bErr := os.Stat(LinuxBinaryPath); bErr == nil {
			st.Installed = true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if ver, sessions, err := PingAt(ctx, LinuxSocketPath); err == nil {
		st.Running = true
		st.Version = ver
		st.ActiveSessions = sessions
	}
	return st
}

// Open requests a configured Linux TUN FD from the running TUN helper.
func Open(ctx context.Context, req OpenRequest) (*Session, error) {
	return OpenAt(ctx, LinuxSocketPath, req)
}

// ServeDefault runs the Linux privileged TUN helper server on sockPath.
func ServeDefault(ctx context.Context, sockPath string, allowedUID int, version string) error {
	if strings.TrimSpace(sockPath) == "" {
		sockPath = LinuxSocketPath
	}
	return Serve(ctx, ServerOptions{
		SocketPath: sockPath,
		AllowedUID: allowedUID,
		Version:    version,
		OpenDevice: openLinuxTUN,
	})
}

func openLinuxTUN(req OpenRequest) (int, string, func(), error) {
	req, err := ValidateOpenRequest(req)
	if err != nil {
		return -1, "", nil, err
	}
	devName := req.Name
	if devName == "" {
		devName = "portrait0"
	}
	if len(devName) > 15 {
		devName = devName[:15]
	}

	tunFD, actualName, err := createLinuxTUNFD(devName)
	if err != nil {
		// If the preferred interface name is already in use, let the kernel pick portrait%d.
		if errors.Is(err, unix.EBUSY) && devName != "portrait%d" {
			tunFD, actualName, err = createLinuxTUNFD("portrait%d")
		}
	}
	if err != nil {
		return -1, "", nil, fmt.Errorf("tunhelper: open /dev/net/tun: %w", err)
	}

	if err := configureLinuxTUN(actualName, req.Prefix, req.SelfAddr, req.MTU); err != nil {
		_ = unix.Close(tunFD)
		return -1, "", nil, err
	}
	// Linux automatically destroys the non-persistent TUN interface and its
	// kernel-installed subnet route as soon as the client closes tunFD.
	return tunFD, actualName, nil, nil
}

func createLinuxTUNFD(name string) (int, string, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR, 0)
	if err != nil {
		return -1, "", err
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		_ = unix.Close(fd)
		return -1, "", err
	}
	ifr.SetUint16(uint16(unix.IFF_TUN | unix.IFF_NO_PI))
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		_ = unix.Close(fd)
		return -1, "", err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return -1, "", err
	}
	var rawIfr [unix.IFNAMSIZ + 64]byte
	if _, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		uintptr(fd),
		uintptr(unix.TUNGETIFF),
		uintptr(unsafe.Pointer(&rawIfr[0])),
	); errno != 0 {
		_ = unix.Close(fd)
		return -1, "", os.NewSyscallError("ioctl TUNGETIFF", errno)
	}
	actual := unix.ByteSliceToString(rawIfr[:])
	if actual == "" {
		actual = name
	}
	return fd, actual, nil
}

func configureLinuxTUN(ifName string, prefix netip.Prefix, selfAddr netip.Addr, mtu uint32) error {
	link, err := netlink.LinkByName(ifName)
	if err != nil {
		return fmt.Errorf("tunhelper: find link %s: %w", ifName, err)
	}
	if err := netlink.LinkSetMTU(link, int(mtu)); err != nil {
		return fmt.Errorf("tunhelper: set MTU on %s: %w", ifName, err)
	}
	addrPrefix := netip.PrefixFrom(selfAddr, prefix.Bits())
	nlAddr, err := netlink.ParseAddr(addrPrefix.String())
	if err != nil {
		return fmt.Errorf("tunhelper: parse addr %s: %w", addrPrefix, err)
	}
	if err := netlink.AddrAdd(link, nlAddr); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("tunhelper: add addr %s on %s: %w", addrPrefix, ifName, err)
	}
	// Bringing the link up lets Linux install the connected subnet route in the
	// main routing table without adding iproute2 policy rules that conflict with Clash.
	if err := netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("tunhelper: bring up %s: %w", ifName, err)
	}
	return nil
}

// SystemdUnit renders the Linux systemd service unit for the TUN helper.
func SystemdUnit(allowedUID int) string {
	return fmt.Sprintf(`[Unit]
Description=Portrait Privileged TUN Helper
After=network.target

[Service]
Type=simple
ExecStart=%s tun-helper serve --socket %s --allowed-uid %d
Restart=always
RestartSec=2s
CapabilityBoundingSet=CAP_NET_ADMIN CAP_CHOWN CAP_FOWNER
AmbientCapabilities=CAP_NET_ADMIN
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
`, LinuxBinaryPath, LinuxSocketPath, allowedUID)
}

// InstallScript builds the root shell script that installs and starts the
// Linux systemd TUN helper service.
func InstallScript(exePath string, uid int) string {
	unit := SystemdUnit(uid)
	parts := []string{
		"set -e",
		fmt.Sprintf(`systemctl stop %s >/dev/null 2>&1 || true`, shellQuote(LinuxServiceName)),
		fmt.Sprintf(`install -d -m 755 %s`, shellQuote(filepath.Dir(LinuxBinaryPath))),
		fmt.Sprintf(`install -m 755 %s %s`, shellQuote(exePath), shellQuote(LinuxBinaryPath)),
		fmt.Sprintf(`cat <<'EOF' > %s`+"\n%sEOF", shellQuote(LinuxUnitPath), unit),
		fmt.Sprintf(`chmod 644 %s`, shellQuote(LinuxUnitPath)),
		`systemctl daemon-reload`,
		fmt.Sprintf(`systemctl enable --now %s`, shellQuote(LinuxServiceName)),
	}
	return strings.Join(parts, "\n") + "\n"
}

// UninstallScript builds the root shell script that removes the Linux TUN helper service.
func UninstallScript() string {
	parts := []string{
		fmt.Sprintf(`systemctl disable --now %s >/dev/null 2>&1 || true`, shellQuote(LinuxServiceName)),
		fmt.Sprintf(`rm -f %s %s %s`, shellQuote(LinuxUnitPath), shellQuote(LinuxBinaryPath), shellQuote(LinuxSocketPath)),
		`systemctl daemon-reload >/dev/null 2>&1 || true`,
	}
	return strings.Join(parts, "\n") + "\n"
}

// InstallGUI prompts once via PolicyKit (`pkexec`) to install the systemd TUN helper.
func InstallGUI(exePath, dataDir string) error {
	if !CanInstallGUI() {
		return ErrGUIUnavailable
	}
	uid := targetUserUID(dataDir)
	out, err := exec.Command("pkexec", "/bin/sh", "-c", InstallScript(exePath, uid)).CombinedOutput()
	if err != nil {
		return pkexecError(out, err)
	}
	return waitHelperReady(8 * time.Second)
}

// Start asks systemd to start the installed helper. A desktop session can
// answer systemd's PolicyKit request; StartGUI falls back to pkexec.
func Start() error {
	return startLinuxService()
}

func StartDirect() error {
	return startLinuxService()
}

func StartGUI() error {
	if Running() {
		return nil
	}
	if err := Start(); err == nil {
		return nil
	}
	if !CanInstallGUI() {
		return ErrGUIUnavailable
	}
	out, err := exec.Command("pkexec", "/bin/sh", "-c", "systemctl start "+shellQuote(LinuxServiceName)).CombinedOutput()
	if err != nil {
		return pkexecError(out, err)
	}
	return waitHelperReady(8 * time.Second)
}

func startLinuxService() error {
	if Running() {
		return nil
	}
	out, err := exec.Command("systemctl", "--no-ask-password", "start", LinuxServiceName).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return waitHelperReady(8 * time.Second)
}

// UninstallGUI prompts via PolicyKit (`pkexec`) to remove the systemd TUN helper.
func UninstallGUI() error {
	if !CanInstallGUI() {
		return ErrGUIUnavailable
	}
	out, err := exec.Command("pkexec", "/bin/sh", "-c", UninstallScript()).CombinedOutput()
	if err != nil {
		return pkexecError(out, err)
	}
	return nil
}

// pkexecError reports a dismissed PolicyKit dialog (exit 126) as ErrAuthCanceled.
func pkexecError(out []byte, err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 126 {
		return ErrAuthCanceled
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return errors.New(msg)
	}
	return err
}

// InstallDirect installs the Linux systemd TUN helper when already root, or via pkexec.
func InstallDirect(exePath, dataDir, _ string) error {
	if os.Geteuid() != 0 {
		return InstallGUI(exePath, dataDir)
	}
	uid := targetUserUID(dataDir)
	out, err := exec.Command("/bin/sh", "-c", InstallScript(exePath, uid)).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return waitHelperReady(8 * time.Second)
}

// UninstallDirect removes the Linux systemd TUN helper when already root, or via pkexec.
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

func targetUserUID(dataDir string) int {
	if os.Geteuid() != 0 {
		return os.Getuid()
	}
	if s := strings.TrimSpace(os.Getenv("SUDO_UID")); s != "" {
		var u int
		if _, err := fmt.Sscanf(s, "%d", &u); err == nil && u > 0 {
			return u
		}
	}
	if strings.TrimSpace(dataDir) != "" {
		if info, err := os.Stat(dataDir); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid > 0 {
				return int(st.Uid)
			}
		}
	}
	return 0
}
