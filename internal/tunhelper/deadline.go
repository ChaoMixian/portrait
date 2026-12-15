package tunhelper

import (
	"net"
	"time"
)

// writeWithDeadline applies a one-shot write deadline and clears it again so a
// long-lived connection is not left with an expiring deadline.
func writeWithDeadline(conn net.Conn, payload []byte, timeout time.Duration) error {
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	_, err := conn.Write(payload)
	_ = conn.SetWriteDeadline(time.Time{})
	return err
}
