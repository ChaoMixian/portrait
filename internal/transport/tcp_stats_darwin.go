package transport

import (
	"net"
	"time"

	"golang.org/x/sys/unix"
)

func tcpCounters(conn *net.TCPConn) (stats tcpStats, ok bool) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return tcpStats{}, false
	}
	_ = raw.Control(func(fd uintptr) {
		info, err := unix.GetsockoptTCPConnectionInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO)
		if err == nil {
			stats = tcpStats{
				sent:    info.Txpackets,
				retrans: info.Txretransmitpackets,
				bytes:   info.Txbytes,
				rtt:     time.Duration(info.Srtt) * time.Millisecond,
			}
			ok = true
		}
	})
	return
}
