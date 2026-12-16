//go:build linux || darwin

package transport

import (
	"net"

	"golang.org/x/sys/unix"
)

// Limit unsent data ahead of small streams while leaving the kernel free to
// size the in-flight window for the bandwidth-delay product of the path.
func tuneTCP(conn *net.TCPConn) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, 8<<10)
	})
}
