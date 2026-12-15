package tunhelper

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync"
)

const (
	// Label is the macOS LaunchDaemon label for the privileged TUN helper.
	Label = "io.portrait.tun-helper"
	// LegacyDaemonLabel is the old macOS root-daemon launchd label cleaned up on install.
	LegacyDaemonLabel = "io.portrait.daemon"
	// LinuxServiceName is the systemd service name for the Linux TUN helper.
	LinuxServiceName = "portrait-tun-helper.service"
	// WindowsServiceName is the native Windows service name for the TUN helper.
	WindowsServiceName = "PortraitTunHelper"

	DarwinBinaryPath = "/Library/PrivilegedHelperTools/io.portrait.tun-helper"
	DarwinPlistPath  = "/Library/LaunchDaemons/io.portrait.tun-helper.plist"
	DarwinSocketPath = "/var/run/portrait-tun-helper.sock"
	DarwinLogPath    = "/var/log/portrait-tun-helper.log"
	LinuxBinaryPath  = "/usr/local/libexec/portrait-tun-helper"
	LinuxUnitPath    = "/etc/systemd/system/portrait-tun-helper.service"
	LinuxSocketPath  = "/run/portrait-tun-helper.sock"

	defaultMTU       = 1500
	minMTU           = 576
	maxMTU           = 9000
	maxPacketPayload = 65535
)

// ErrUnsupported is returned on platforms without a privileged TUN helper.
var ErrUnsupported = errors.New("tunhelper: not supported on this platform")

// Stable errors surfaced to the UI, which translates them by ErrorCode.
var (
	ErrAuthCanceled   = errors.New("tunhelper: administrator authorization canceled")
	ErrStartTimeout   = errors.New("tunhelper: service installed but did not start in time")
	ErrGUIUnavailable = errors.New("tunhelper: graphical installation requires pkexec and systemd")
	ErrNeedsUpdate    = errors.New("tunhelper: installed service needs an update to match this Portrait build")
)

// EnsureRunning starts an installed helper that is not currently running.
// It is a no-op when the helper is unsupported, not installed, or already up.
// A start that needs OS authorization is left to StartGUI.
func EnsureRunning() error {
	st := StatusInfo()
	if !st.Supported || !st.Installed || st.Running {
		return nil
	}
	// A stopped helper may be an old copy left by a previous app build. Do not
	// start it; the explicit update path reinstalls the current payload.
	if exe, err := os.Executable(); err == nil {
		if match, err := InstalledPayloadMatches(exe); err == nil && !match {
			return ErrNeedsUpdate
		}
	}
	return Start()
}

// InstalledPayloadMatches reports whether the installed helper binary is the
// same payload as exe. It is used before starting a stopped helper and before
// an explicit start/update action.
func InstalledPayloadMatches(exePath string) (bool, error) {
	installed := InstalledBinaryPath()
	if strings.TrimSpace(installed) == "" {
		return false, ErrUnsupported
	}
	return samePayload(installed, exePath)
}

func samePayload(a, b string) (bool, error) {
	aInfo, err := os.Stat(a)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if aInfo.Size() != bInfo.Size() {
		return false, nil
	}
	aHash, err := fileSHA256(a)
	if err != nil {
		return false, err
	}
	bHash, err := fileSHA256(b)
	if err != nil {
		return false, err
	}
	return aHash == bHash, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// ErrorCode maps a helper error to a stable code for UI localization.
func ErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrAuthCanceled):
		return "auth_canceled"
	case errors.Is(err, ErrStartTimeout):
		return "start_timeout"
	case errors.Is(err, ErrGUIUnavailable):
		return "gui_unavailable"
	case errors.Is(err, ErrNeedsUpdate):
		return "needs_update"
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	}
	return ""
}

// OpenRequest asks the helper to create a TUN interface, configure its IPv4
// address and subnet route, and attach it to the calling Portrait process.
type OpenRequest struct {
	Name     string
	Prefix   netip.Prefix
	SelfAddr netip.Addr
	MTU      uint32
}

// Status reports the installation and runtime status of the TUN helper service.
type Status struct {
	Supported      bool   `json:"supported"`
	Installed      bool   `json:"installed"`
	Running        bool   `json:"running"`
	Version        string `json:"version,omitempty"`
	ActiveSessions int    `json:"activeSessions,omitempty"`
	ServiceName    string `json:"serviceName,omitempty"`
	SocketPath     string `json:"socketPath,omitempty"`
	BinaryPath     string `json:"binaryPath,omitempty"`
}

// Session represents an active TUN lease held against the helper service.
// On macOS/Linux the helper passes a real OS TUN file descriptor via SCM_RIGHTS
// (accessed via TakeFD). On Windows the helper streams raw IP packets over an
// authenticated local stream (accessed via PacketStream).
type Session struct {
	Device   string
	Prefix   netip.Prefix
	SelfAddr netip.Addr
	Stream   *PacketStream

	mu      sync.Mutex
	fd      int
	fdTaken bool
	closeFn func() error
}

// HasFD reports whether this session carries a transferable OS file descriptor.
func (s *Session) HasFD() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fd >= 0 && !s.fdTaken
}

// TakeFD transfers ownership of the TUN file descriptor to the caller (e.g. sing-tun).
// Once taken, Session.Close will only tear down the helper control session and route.
func (s *Session) TakeFD() int {
	if s == nil {
		return -1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fdTaken || s.fd < 0 {
		return -1
	}
	s.fdTaken = true
	return s.fd
}

// Close releases the helper session (removing the installed route/adapter) and
// closes the TUN FD if ownership was not transferred via TakeFD.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	fn := s.closeFn
	s.closeFn = nil
	s.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

// PacketStream frames raw IP packets with a 2-byte big-endian length prefix
// over a stream connection (used by the Windows TUN helper service).
type PacketStream struct {
	rwc     io.ReadWriteCloser
	readMu  sync.Mutex
	writeMu sync.Mutex
}

// NewPacketStream wraps rwc with length-prefixed IP packet framing.
func NewPacketStream(rwc io.ReadWriteCloser) *PacketStream {
	return &PacketStream{rwc: rwc}
}

// ReadPacket reads one framed IP packet into p and returns its length.
func (ps *PacketStream) ReadPacket(p []byte) (int, error) {
	ps.readMu.Lock()
	defer ps.readMu.Unlock()
	var hdr [2]byte
	if _, err := io.ReadFull(ps.rwc, hdr[:]); err != nil {
		return 0, err
	}
	size := int(binary.BigEndian.Uint16(hdr[:]))
	if size == 0 {
		return 0, nil
	}
	if size > len(p) {
		// Discard oversized packet to preserve stream framing.
		if _, err := io.CopyN(io.Discard, ps.rwc, int64(size)); err != nil {
			return 0, err
		}
		return 0, io.ErrShortBuffer
	}
	if _, err := io.ReadFull(ps.rwc, p[:size]); err != nil {
		return 0, err
	}
	return size, nil
}

// WritePacket writes one length-prefixed IP packet to the underlying stream.
func (ps *PacketStream) WritePacket(p []byte) (int, error) {
	if len(p) > maxPacketPayload {
		return 0, fmt.Errorf("tunhelper: packet too large (%d bytes)", len(p))
	}
	ps.writeMu.Lock()
	defer ps.writeMu.Unlock()
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(p)))
	if _, err := ps.rwc.Write(hdr[:]); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	return ps.rwc.Write(p)
}

// Close closes the underlying stream.
func (ps *PacketStream) Close() error {
	if ps == nil || ps.rwc == nil {
		return nil
	}
	return ps.rwc.Close()
}

// ValidateOpenRequest enforces strict least-privilege bounds on TUN requests
// before the helper touches any kernel network state.
func ValidateOpenRequest(req OpenRequest) (OpenRequest, error) {
	if !req.Prefix.IsValid() || !req.Prefix.Addr().Is4() {
		return OpenRequest{}, errors.New("tunhelper: prefix must be a valid IPv4 CIDR")
	}
	req.Prefix = req.Prefix.Masked()
	// Refuse overly broad routes (e.g. 0.0.0.0/0 default route hijacking) and
	// prefixes too small to hold both selfAddr and selfAddr.Next().
	if req.Prefix.Bits() < 8 || req.Prefix.Bits() > 30 {
		return OpenRequest{}, fmt.Errorf("tunhelper: prefix length /%d must be between /8 and /30", req.Prefix.Bits())
	}
	req.SelfAddr = req.SelfAddr.Unmap()
	if !req.SelfAddr.IsValid() || !req.SelfAddr.Is4() {
		return OpenRequest{}, errors.New("tunhelper: selfAddr must be a valid IPv4 address")
	}
	if !req.Prefix.Contains(req.SelfAddr) || !req.Prefix.Contains(req.SelfAddr.Next()) {
		return OpenRequest{}, fmt.Errorf("tunhelper: selfAddr %s must lie inside %s", req.SelfAddr, req.Prefix)
	}
	if req.MTU == 0 {
		req.MTU = defaultMTU
	}
	if req.MTU < minMTU || req.MTU > maxMTU {
		return OpenRequest{}, fmt.Errorf("tunhelper: mtu %d out of range [%d, %d]", req.MTU, minMTU, maxMTU)
	}
	req.Name = strings.TrimSpace(req.Name)
	if len(req.Name) > 32 {
		return OpenRequest{}, errors.New("tunhelper: interface name too long")
	}
	return req, nil
}

type wireRequest struct {
	Op       string `json:"op"`
	Token    string `json:"token,omitempty"`
	Name     string `json:"name,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	SelfAddr string `json:"selfAddr,omitempty"`
	MTU      uint32 `json:"mtu,omitempty"`
}

type wireResponse struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Version  string `json:"version,omitempty"`
	Sessions int    `json:"sessions,omitempty"`
	Device   string `json:"device,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	SelfAddr string `json:"selfAddr,omitempty"`
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:@", r)) {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
