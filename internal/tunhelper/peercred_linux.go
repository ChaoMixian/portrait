//go:build (linux) && !android && !ios

package tunhelper

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

func peerUID(conn *net.UnixConn) (int, error) {
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	var ctlErr error
	if err := rawConn.Control(func(fd uintptr) {
		cred, ctlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if ctlErr != nil {
		return -1, fmt.Errorf("SO_PEERCRED: %w", ctlErr)
	}
	return int(cred.Uid), nil
}
