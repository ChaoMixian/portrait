package transport

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"portrait/internal/topology"
)

// The first lane opens a stream once. Later lanes identify it by authenticated
// peer, random ID and generation. A missing resume target is never recreated.
const flowHeaderSize = 16 + 8 + 8 + 8

// Publish a new flow with its lock held until its first carrier is ready.
// Both ends use the same admission and shutdown checks.
func (s *Service) registerFlow(key flowKey, p *peerSession, raw net.Conn, opener, pinned bool) *flow {
	f := &flow{key: key, opener: opener, pinned: pinned, received: make(map[uint64]flowFrame)}
	f.changed = sync.NewCond(&f.mu)
	f.mu.Lock()
	defer f.mu.Unlock()
	s.mu.Lock()
	if s.closed.Load() || s.ctx.Err() != nil || s.flows[key] != nil {
		s.mu.Unlock()
		_ = raw.Close()
		return nil
	}
	s.flows[key] = f
	s.mu.Unlock()
	s.replaceCarrier(f, p, raw, 1)
	return f
}

func (s *Service) findFlow(key flowKey) *flow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.flows[key]
}

func (s *Service) openFlow(ctx context.Context, p *peerSession, pinned bool) (net.Conn, error) {
	key := flowKey{peer: p.nodeID}
	rand.Read(key.id[:])
	var hdr [flowHeaderSize]byte
	copy(hdr[:], key.id[:])
	// On the initial open the generation field holds the pin flag.
	if pinned {
		binary.BigEndian.PutUint64(hdr[16:], 1)
	}
	raw, err := p.openFlowStream(ctx, streamKindFlow, hdr)
	if err != nil {
		return nil, err
	}
	f := s.registerFlow(key, p, raw, true, pinned)
	if f == nil {
		return nil, net.ErrClosed
	}
	return f, nil
}

// Send the stream kind and migration coordinates in the same write.
func (p *peerSession) openFlowStream(ctx context.Context, kind byte, hdr [flowHeaderSize]byte) (net.Conn, error) {
	var preface [1 + flowHeaderSize]byte
	preface[0] = kind
	copy(preface[1:], hdr[:])
	return p.openPrefixedStream(ctx, preface[:])
}

func readFlowHeader(raw net.Conn, peer string) (flowKey, uint64, uint64, uint64, error) {
	var hdr [flowHeaderSize]byte
	key := flowKey{peer: peer}
	_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(raw, hdr[:]); err != nil {
		return key, 0, 0, 0, err
	}
	copy(key.id[:], hdr[:16])
	return key, binary.BigEndian.Uint64(hdr[16:]), binary.BigEndian.Uint64(hdr[24:]), binary.BigEndian.Uint64(hdr[32:]), nil
}

func (f *flow) header(gen uint64) [flowHeaderSize]byte {
	var hdr [flowHeaderSize]byte
	copy(hdr[:], f.key.id[:])
	binary.BigEndian.PutUint64(hdr[16:], gen)
	binary.BigEndian.PutUint64(hdr[24:], f.consumed)
	binary.BigEndian.PutUint64(hdr[32:], f.contiguous())
	return hdr
}

func (s *Service) acceptFlow(p *peerSession, raw net.Conn, kind byte) {
	key, gen, ack, buffered, err := readFlowHeader(raw, p.nodeID)
	if err != nil {
		_ = raw.Close()
		return
	}
	if kind == streamKindResume {
		f := s.findFlow(key)
		if f == nil {
			_ = raw.Close()
			return
		}
		f.mu.Lock()
		if f.opener || f.pinned || f.err != nil || gen <= f.generation || !f.resumeOffsets(ack, buffered) {
			f.mu.Unlock()
			_ = raw.Close()
			return
		}
		var response [16]byte
		binary.BigEndian.PutUint64(response[:], f.consumed)
		binary.BigEndian.PutUint64(response[8:], f.contiguous())
		f.changed.Broadcast()
		f.mu.Unlock()

		// The old carrier stays usable while the resume reply is in flight.
		// A late reply cannot supersede a newer accepted generation.
		_, err := raw.Write(response[:])
		f.mu.Lock()
		if err != nil || f.err != nil || gen <= f.generation {
			f.mu.Unlock()
			_ = raw.Close()
			return
		}
		s.replaceCarrier(f, p, raw, gen)
		f.mu.Unlock()
		return
	}
	if gen > 1 || ack != 0 || buffered != 0 {
		_ = raw.Close()
		return
	}
	f := s.registerFlow(key, p, raw, false, gen == 1)
	if f == nil {
		return
	}
	select {
	case s.dataAcceptCh <- inboundDataStream{peerID: p.nodeID, conn: f}:
	case <-s.done:
	}
}

func (f *flow) hasLane(lane *flowLane) bool { return slices.Contains(f.lanes, lane) }

// Called with f.mu held. Fence old readers before making outstanding frames
// eligible for retransmission. A late callback cannot detach a newer lane.
func (s *Service) replaceCarrier(f *flow, p *peerSession, raw net.Conn, gen uint64) {
	_ = raw.SetDeadline(time.Time{})
	old := f.lanes
	f.lanes = nil
	f.session = p
	f.generation = gen
	if gen > 1 {
		f.lastMove = time.Now()
	}
	f.detached = time.Time{}
	f.local, f.remote = raw.LocalAddr(), raw.RemoteAddr()
	for i := range f.sent {
		f.sent[i].lane = nil
	}
	f.cursor = 0
	f.reported = 0
	f.ackDue = f.consumed > 0
	s.startLane(f, p.dataStream(raw))
	for _, lane := range old {
		s.wg.Go(func() { abortLane(lane) })
	}
}

func abortLane(lane *flowLane) {
	// A QUIC FIN alone does not interrupt a blocked Write. Old generations
	// already retain their unconfirmed bytes in the logical flow.
	if paced, ok := lane.Conn.(*pacedStream); ok {
		if q, ok := paced.Conn.(*quicStreamConn); ok {
			q.CancelWrite(0)
			q.CancelRead(0)
		}
	}
	_ = lane.SetDeadline(time.Now())
	_ = lane.Close()
}

func (s *Service) startLane(f *flow, conn net.Conn) {
	lane := &flowLane{Conn: conn, lastProgress: time.Now()}
	f.lanes = append(f.lanes, lane)
	f.changed.Broadcast()
	s.wg.Go(func() { s.laneEnded(f, lane, f.readLane(lane)) })
	s.wg.Go(func() { s.laneEnded(f, lane, f.writeLane(lane)) })
}

func (s *Service) laneEnded(f *flow, lane *flowLane, err error) {
	f.mu.Lock()
	index := slices.Index(f.lanes, lane)
	if index < 0 {
		f.mu.Unlock()
		return
	}
	if err == nil || errors.Is(err, errFlowProtocol) || f.remoteClosed || (f.closed && len(f.sent) == 0) {
		f.mu.Unlock()
		s.endFlow(f, err)
		return
	}
	f.lanes = slices.Delete(f.lanes, index, index+1)
	for i := range f.sent {
		if f.sent[i].lane == lane {
			f.sent[i].lane = nil
		}
	}
	f.cursor = 0
	f.reported = 0
	f.ackDue = f.consumed > 0
	detached := len(f.lanes) == 0
	if detached {
		f.detached = time.Now()
	}
	f.changed.Broadcast()
	f.mu.Unlock()
	abortLane(lane)
	if detached && f.pinned {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		s.endFlow(f, err)
	}
}

func (s *Service) endFlow(f *flow, err error) {
	f.mu.Lock()
	if f.err != nil {
		f.mu.Unlock()
		return
	}
	if err == nil {
		err = io.EOF
	}
	f.err = err
	lanes := f.lanes
	f.lanes = nil
	for _, frame := range f.sent {
		frame.release()
	}
	for _, frame := range f.received {
		frame.release()
	}
	if f.ackTimer != nil {
		f.ackTimer.Stop()
	}
	f.sendQueue = nil
	f.sent = nil
	f.received = nil
	f.changed.Broadcast()
	f.mu.Unlock()
	s.mu.Lock()
	if s.flows[f.key] == f {
		delete(s.flows, f.key)
	}
	s.mu.Unlock()
	for _, lane := range lanes {
		if err == io.EOF {
			_ = lane.SetWriteDeadline(time.Now())
			_ = lane.Close()
		} else {
			abortLane(lane)
		}
	}
}

func (s *Service) maintainFlows(ctx context.Context) {
	defer s.wg.Done()
	tick := time.NewTicker(300 * time.Millisecond)
	var flows []*flow
	var activeUDP []*peerSession
	targets := make(map[*peerSession]flowTarget)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
		s.mu.RLock()
		flows = flows[:0]
		for _, f := range s.flows {
			flows = append(flows, f)
		}
		now := time.Now()
		// Pinned UDP and legacy streams bypass the flow registry. Probe only
		// sessions with recent writes, including direct paths that went silent.
		for key, p := range s.peers {
			if key.protocol == topology.MeshUDP && now.UnixNano()-p.pacer.lastWrite.Load() < int64(2*time.Second) {
				activeUDP = append(activeUDP, p)
			}
		}
		s.mu.RUnlock()
		stopping := ctx.Err() != nil
		for _, peer := range activeUDP {
			if peer.stalled(now) && peer.lastProbe.Load() > peer.lastPong.Load() {
				s.repairUDP(peer, now)
			}
			peer.probeFlow(now)
		}
		clear(activeUDP)
		activeUDP = activeUDP[:0]
		for _, f := range flows {
			if stopping {
				s.endFlow(f, net.ErrClosed)
			} else {
				s.checkFlow(f, now, targets)
			}
		}
		clear(flows)
		clear(targets)
		if stopping {
			return
		}
	}
}

type flowTarget struct {
	preferred *peerSession
	active    *peerSession
	probed    bool
}

func (s *Service) checkFlow(f *flow, now time.Time, targets map[*peerSession]flowTarget) {
	f.mu.Lock()
	if f.err != nil || f.session == nil {
		f.mu.Unlock()
		return
	}
	if (!f.detached.IsZero() && now.Sub(f.detached) > flowGrace) || (!f.closing.IsZero() && now.Sub(f.closing) > flowGrace) {
		f.mu.Unlock()
		s.endFlow(f, io.ErrUnexpectedEOF)
		return
	}
	defer f.mu.Unlock()
	if f.switching {
		return
	}
	if f.opener && !f.pinned {
		if target := s.migrationTarget(f, now, targets); target != nil {
			f.switching = true
			f.generation++
			hdr := f.header(f.generation)
			s.wg.Go(func() { s.resumeFlow(f, target, hdr) })
			return
		}
	}
	if f.session.protocol == topology.MeshTCP && len(f.lanes) > 0 {
		s.checkAux(f, now)
	}
}

// Once the default UDP path recovers, a comparable RTT is enough to leave TCP.
// Other quality changes require a large improvement.
func migrationGain(current, target int64, returnToUDP bool) bool {
	if current <= 0 || target <= 0 {
		return false
	}
	if returnToUDP {
		return !keepTCP(target, current)
	}
	return target < current-60 || target*4 < current*3
}

func (s *Service) migrationTarget(f *flow, now time.Time, targets map[*peerSession]flowTarget) *peerSession {
	current := f.session
	choice, checked := targets[current]
	if !checked {
		choice.preferred = s.liveSession(f.key.peer)
		targets[current] = choice
	}
	target := choice.preferred
	detached := len(f.lanes) == 0
	// Share the active probe across flows on this session.
	if detached || f.outstanding > 0 || now.Sub(time.Unix(0, current.lastTraffic.Load())) < 3*time.Second {
		if !choice.probed {
			choice.active = s.activeTarget(current, target, now)
			choice.probed = true
			targets[current] = choice
		}
		target = choice.active
	}

	if target == nil || !target.supportsFlow || (target == current && !detached) {
		return nil
	}

	// Recovery takes precedence over the cooldown for quality changes.
	if detached || current.isClosed() || current.silence(now) > current.heartbeatTimeout() {
		return target
	}

	pref := s.preference(f.key.peer)
	if pref == target.protocol && pref != current.protocol {
		if !target.healthy() || now.Sub(target.since) < 2*time.Second {
			return nil
		}
		return target
	}

	if now.Sub(f.lastMove) < switchHysteresis || now.Sub(target.since) < 3*time.Second {
		return nil
	}

	// Escaping loss takes priority over a latency improvement.
	escapeLoss := current.lossy() && !target.lossy()
	if !escapeLoss {
		returnToUDP := current.protocol == topology.MeshTCP && target.protocol == topology.MeshUDP && pref != topology.MeshTCP
		if !current.rttReady.Load() || target.healthyStreak.Load() < minHealthyCount ||
			!migrationGain(current.rttMs.Load(), target.rttMs.Load(), returnToUDP) ||
			!migrationGain(current.rttEMA.Load(), target.rttEMA.Load(), returnToUDP) {
			return nil
		}
	}

	if target.stalled(now) {
		target.probeFlow(now)
		return nil
	}

	return target
}

func (s *Service) activeTarget(current, target *peerSession, now time.Time) *peerSession {
	current.probeFlow(now)

	needsAlternative := current.needsAlternative()
	if !current.probeLate(now) && !needsAlternative {
		return target
	}

	alternate := topology.MeshTCP
	if current.protocol == topology.MeshTCP {
		alternate = topology.MeshUDP
	}

	other := s.sessionFor(sessionKey{current.nodeID, alternate})
	if other == nil {
		if needsAlternative {
			s.prepareAlternative(current, now)
		}
		return target
	}

	other.probeFlow(now)

	if needsAlternative && current.stalled(now) && other.healthy() && !other.probeLate(now) &&
		other.healthyStreak.Load() >= minHealthyCount-1 {
		return other
	}

	return target
}

func (s *Service) resumeFlow(f *flow, p *peerSession, hdr [flowHeaderSize]byte) {
	defer func() {
		f.mu.Lock()
		f.switching = false
		f.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	defer cancel()
	raw, err := p.openFlowStream(ctx, streamKindResume, hdr)
	if err != nil {
		return
	}
	deadline, _ := ctx.Deadline()
	_ = raw.SetDeadline(deadline)
	var response [16]byte
	if _, err = io.ReadFull(raw, response[:]); err != nil {
		_ = raw.Close()
		return
	}
	f.mu.Lock()
	if f.err != nil || !f.resumeOffsets(binary.BigEndian.Uint64(response[:]), binary.BigEndian.Uint64(response[8:])) {
		f.mu.Unlock()
		_ = raw.Close()
		return
	}
	s.replaceCarrier(f, p, raw, f.generation)
	f.mu.Unlock()
}
