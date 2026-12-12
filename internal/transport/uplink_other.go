//go:build !darwin

package transport

import "net"

// Pinning is only implemented on macOS for now; elsewhere the OS route wins.
const uplinkSupported = false

func bindToInterface(*net.UDPConn, int) error { return nil }

func defaultRouteInterfaces() []int { return nil }
