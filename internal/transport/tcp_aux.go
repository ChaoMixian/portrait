package transport

import (
	"context"
	"encoding/binary"
	"net"
	"sync"
	"time"

	"portrait/internal/topology"
)

// Independent TCP congestion windows help a backlogged flow keep making
// progress during retransmission stalls. Limit extras across the whole peer,
// not per application stream. Every lane uses full mesh mTLS.
const maxAux = 4

func (s *Service) checkAux(f *flow, now time.Time) {
	p := f.session
	// Idle lanes must give their slots back. A half-open auxiliary socket
	// must not keep an unacknowledged frame at the head of the stream.
	for _, lane := range f.lanes {
		if _, ok := lane.Conn.(*auxConn); ok && now.Sub(lane.lastProgress) > 10*time.Second {
			_ = lane.SetDeadline(now)
		}
	}
	if p.isClosed() || p.tcp == nil || len(f.lanes)+f.auxPending >= 1+maxAux || f.outstanding < 64<<10 || now.Before(f.nextAux) {
		return
	}
	// A first probe often precedes the first retransmit. Recheck a growing
	// backlog promptly, but back off once a dial is actually attempted.
	f.nextAux = now.Add(250 * time.Millisecond)
	limit := maxAux
	if !p.lossy() {
		stats, ok := tcpCounters(p.tcp)
		if !ok || stats.retrans < 2 || stats.retrans*100 < stats.sent*2 {
			return
		}
		if stats.retrans*100 < stats.sent*5 {
			limit = 2
		}
	}
	if len(f.lanes)+f.auxPending > limit {
		return
	}
	f.nextAux = now.Add(time.Second)
	// A listener can be behind NAT. Dial only the peer's advertised addresses
	// or the address of an already authenticated outbound connection.
	var targets []string
	if p.outbound {
		targets = []string{p.tcp.RemoteAddr().String()}
	} else {
		targets = s.tcpCandidates(p.nodeID)
	}
	if len(targets) == 0 {
		return
	}
	hdr := f.header(f.generation)
	for i := len(f.lanes) + f.auxPending; i <= limit; i++ {
		select {
		case p.auxSlots <- struct{}{}:
		default:
			return
		}
		f.auxPending++
		s.wg.Go(func() { s.dialAux(f, p, hdr, targets) })
	}
}

func (s *Service) dialAux(f *flow, p *peerSession, hdr [flowHeaderSize]byte, targets []string) {
	attached := false
	defer func() {
		f.mu.Lock()
		f.auxPending--
		f.mu.Unlock()
		if !attached {
			<-p.auxSlots
		}
	}()
	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	defer cancel()
	dialer := s.tcpDialer()
	for _, addr := range targets {
		if ctx.Err() != nil {
			return
		}
		raw, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			continue
		}
		link, err := s.handshakeTCP(ctx, raw, p.nodeID, true, true)
		if err != nil {
			_ = raw.Close()
			continue
		}
		deadline, _ := ctx.Deadline()
		_ = raw.SetDeadline(deadline)
		_, err = link.conn.Write(hdr[:])
		f.mu.Lock()
		if err == nil && f.err == nil && f.session == p && f.generation == binary.BigEndian.Uint64(hdr[16:]) && len(f.lanes) > 0 && !f.switching {
			s.attachAux(f, link.conn, p)
			attached = true
		}
		f.mu.Unlock()
		if !attached {
			_ = raw.Close()
		}
		return
	}
}

func (s *Service) acceptAux(link *tcpLink) {
	key, gen, ack, _, err := readFlowHeader(link.conn, link.key.nodeID)
	f := s.findFlow(key)
	if err != nil || f == nil {
		_ = link.conn.Close()
		return
	}
	f.mu.Lock()
	p := f.session
	if f.err == nil && len(f.lanes) > 0 && f.generation == gen && p.protocol == topology.MeshTCP && !p.isClosed() {
		select {
		case p.auxSlots <- struct{}{}:
			if f.acknowledge(ack) {
				s.attachAux(f, link.conn, p)
				f.mu.Unlock()
				return
			}
			<-p.auxSlots
		default:
		}
	}
	f.mu.Unlock()
	_ = link.conn.Close()
}

type auxConn struct {
	net.Conn
	slots chan struct{}
	once  sync.Once
}

func (c *auxConn) Close() error {
	c.once.Do(func() { <-c.slots })
	return c.Conn.Close()
}

func (s *Service) attachAux(f *flow, conn net.Conn, p *peerSession) {
	_ = conn.SetDeadline(time.Time{})
	s.startLane(f, &auxConn{Conn: conn, slots: p.auxSlots})
}
