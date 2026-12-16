//go:build !linux && !darwin

package transport

import "net"

func tuneTCP(*net.TCPConn) {}

func tcpCounters(*net.TCPConn) (tcpStats, bool) { return tcpStats{}, false }
