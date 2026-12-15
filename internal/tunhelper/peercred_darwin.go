//go:build (darwin) && !android && !ios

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
	var cred *unix.Xucred
	var ctlErr error
	if err := rawConn.Control(func(fd uintptr) {
		cred, ctlErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if ctlErr != nil {
		return -1, fmt.Errorf("LOCAL_PEERCRED: %w", ctlErr)
	}
	return int(cred.Uid), nil
}
