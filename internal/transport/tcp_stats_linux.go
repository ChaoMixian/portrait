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
		info, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
		if err == nil {
			stats = tcpStats{
				sent:    uint64(info.Data_segs_out),
				retrans: uint64(info.Total_retrans),
				bytes:   info.Bytes_acked,
				rtt:     time.Duration(info.Rtt) * time.Microsecond,
			}
			ok = true
		}
	})
	return
}
