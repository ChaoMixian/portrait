package transport

import (
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	bulkChunk    = 4096
	maxPacedRate = 2 << 20 // bytes/s
)

// Both protocols already control congestion. Only pace bulk writes
// when queueing on a busy, narrow link is inflating the measured RTT.
// Heartbeats and short writes bypass this budget, shared by all streams.
type bulkPacer struct {
	lastSample     time.Time
	lastShort      atomic.Int64
	lastWrite      atomic.Int64
	baseRTT        time.Duration
	lastBytes      uint64
	bytesPerSecond atomic.Int64
	mu             sync.Mutex
	next           time.Time
}

func (p *bulkPacer) sample(now time.Time, sentBytes uint64, rtt time.Duration, recovered bool) {
	elapsed := now.Sub(p.lastSample)
	sent := sentBytes - min(sentBytes, p.lastBytes)
	p.lastSample, p.lastBytes = now, sentBytes
	if recovered || p.baseRTT == 0 || rtt < p.baseRTT {
		p.baseRTT = rtt
	}
	interactive := now.Sub(time.Unix(0, p.lastShort.Load())) < max(time.Second, 2*rtt)
	if !interactive || recovered || elapsed < 500*time.Millisecond || elapsed > 3*time.Second || p.baseRTT <= 0 {
		p.bytesPerSecond.Store(0)
		return
	}
	rate := int64(float64(sent) / elapsed.Seconds())
	if rate < 48<<10 || rate > maxPacedRate {
		p.bytesPerSecond.Store(0)
		return
	}
	queued := rtt - p.baseRTT
	limit := p.bytesPerSecond.Load()
	switch {
	case queued > max(50*time.Millisecond, p.baseRTT):
		// Match the measured rate, leaving extra room for deep queues.
		limit = rate
		if queued > 3*p.baseRTT {
			limit = rate * 95 / 100
		}
	case limit > 0 && queued < max(40*time.Millisecond, p.baseRTT/2):
		limit = limit * 115 / 100
	}
	if limit > maxPacedRate || limit > 2*rate {
		limit = 0
	}
	p.bytesPerSecond.Store(limit)
}

// Reserve at most one small burst at a time. Keep the queue bounded even
// if many simultaneous transfers are waiting or a path changes.
func (p *bulkPacer) reserve(size int) time.Duration {
	rate := p.bytesPerSecond.Load()
	if rate == 0 {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.next.After(now) {
		return p.next.Sub(now)
	}
	// Compensate for scheduler granularity without accruing idle credit.
	p.next = p.next.Add(time.Duration(size) * time.Second / time.Duration(rate))
	if p.next.Before(now) {
		p.next = now.Add(time.Duration(size) * time.Second / time.Duration(rate))
	}
	return 0
}

type pacedStream struct {
	net.Conn
	done       <-chan struct{}
	pacer      *bulkPacer
	writeMu    sync.Mutex
	deadlineMu sync.Mutex
	deadline   time.Time
	wake       chan struct{}
	closed     bool
}

func (c *pacedStream) Close() error {
	c.deadlineMu.Lock()
	c.closed = true
	if c.wake != nil {
		close(c.wake)
		c.wake = nil
	}
	c.deadlineMu.Unlock()
	return c.Conn.Close()
}

func (c *pacedStream) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}

func (c *pacedStream) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

func (c *pacedStream) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	c.deadline = t
	if c.wake != nil {
		close(c.wake)
		c.wake = nil
	}
	return c.Conn.SetWriteDeadline(t)
}

func (c *pacedStream) wait(delay time.Duration) error {
	c.deadlineMu.Lock()
	if c.closed {
		c.deadlineMu.Unlock()
		return net.ErrClosed
	}
	if !c.deadline.IsZero() {
		delay = min(delay, time.Until(c.deadline))
	}
	if c.wake == nil {
		c.wake = make(chan struct{})
	}
	wake := c.wake
	c.deadlineMu.Unlock()
	if delay <= 0 {
		return os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-c.done:
		return net.ErrClosed
	case <-wake:
	case <-timer.C:
	}
	return nil
}

func (c *pacedStream) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	now := time.Now().UnixNano()
	c.pacer.lastWrite.Store(now)
	if len(b) <= bulkChunk {
		c.pacer.lastShort.Store(now)
		return c.Conn.Write(b)
	}
	total := 0
	for len(b) > 0 {
		chunk := len(b)
		if c.pacer.bytesPerSecond.Load() != 0 {
			chunk = min(chunk, bulkChunk)
			if delay := c.pacer.reserve(chunk); delay > 0 {
				if err := c.wait(delay); err != nil {
					return total, err
				}
				continue
			}
		}
		n, err := c.Conn.Write(b[:chunk])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
		b = b[n:]
	}
	return total, nil
}
