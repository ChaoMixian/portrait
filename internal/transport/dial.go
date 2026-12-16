package transport

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"portrait/internal/topology"
)

const (
	fallbackDelay = 250 * time.Millisecond
	pingInterval  = time.Second
	probeAfter    = 1500 * time.Millisecond
	sessionExpiry = 18 * time.Second
)

func (s *Service) preference(id string) topology.MeshTransport {
	self, _ := s.opts.CRDT.GetNode(s.opts.Identity.NodeID)
	return self.PreferredTransport(id)
}

func (s *Service) sessionFor(key sessionKey) *peerSession {
	s.mu.RLock()
	p := s.peers[key]
	s.mu.RUnlock()
	if p.isClosed() {
		return nil
	}
	return p
}

// New and migrating streams use the same selection. A pin bypasses
// preference and quality comparisons.
func (s *Service) liveSession(id string) *peerSession {
	udp := s.sessionFor(sessionKey{id, topology.MeshUDP})
	tcp := s.sessionFor(sessionKey{id, topology.MeshTCP})
	if !tcp.healthy() {
		if udp.healthy() {
			return udp
		}
		return nil
	}
	if !udp.healthy() {
		return tcp
	}
	if udp.chooseTCP(&tcp.pathQuality, s.preference(id)) {
		return tcp
	}
	return udp
}

func (s *Service) snapshotSessions(exclude string) []*peerSession {
	s.mu.RLock()
	ids := make(map[string]struct{}, len(s.peers))
	for k := range s.peers {
		if k.nodeID != exclude {
			ids[k.nodeID] = struct{}{}
		}
	}
	s.mu.RUnlock()
	out := make([]*peerSession, 0, len(ids))
	for id := range ids {
		if p := s.liveSession(id); p != nil {
			out = append(out, p)
		}
	}
	return out
}

// raceCarriers starts the fallback after a short head start, or immediately
// on failure. Only authentication is raced, never a caller's data stream.
func raceCarriers(ctx context.Context, preferTCP bool, udp, tcp func(context.Context) error) error {
	first, second := udp, tcp
	if preferTCP {
		first, second = tcp, udp
	}
	ctx, cancel := context.WithCancel(ctx)
	var attempts sync.WaitGroup
	defer attempts.Wait()
	defer cancel()
	results := make(chan error, 2)
	attempts.Go(func() { results <- first(ctx) })
	timer := time.NewTimer(fallbackDelay)
	defer timer.Stop()
	var firstErr error
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-results:
		if err == nil {
			return nil
		}
		firstErr = err
	case <-timer.C:
	}
	attempts.Go(func() { results <- second(ctx) })
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-results:
			if err == nil {
				return nil
			}
			if firstErr != nil {
				return errors.Join(firstErr, err)
			}
			firstErr = err
		}
	}
}

// Resolve hostnames with the same cancellation boundary as the dial race.
func resolveSeed(ctx context.Context, addr string) (*net.UDPAddr, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("transport: no seed address")
	}
	for _, ip := range ips {
		if ip.IP.To4() != nil {
			return net.ResolveUDPAddr("udp", net.JoinHostPort(ip.String(), port))
		}
	}
	return net.ResolveUDPAddr("udp", net.JoinHostPort(ips[0].String(), port))
}

// DialPeer bootstraps from an address even when all UDP discovery is blocked.
func (s *Service) DialPeer(ctx context.Context, addr string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.closed.Load() || s.quicTransport == nil {
		return net.ErrClosed
	}
	addr = strings.TrimSpace(addr)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	remember := func(id string) {
		s.mu.Lock()
		s.seedOwners[addr] = id
		s.mu.Unlock()
	}
	udp := func(ctx context.Context) error {
		target, err := resolveSeed(ctx, addr)
		if err != nil {
			return err
		}
		id, err := s.probeAddrSync(ctx, target)
		if err != nil {
			return err
		}
		remember(id)
		return s.dialProtocol(ctx, sessionKey{id, topology.MeshUDP})
	}
	tcp := func(ctx context.Context) error {
		id, err := s.dialTCP(ctx, "", []string{addr})
		if err == nil {
			remember(id)
		}
		return err
	}
	return raceCarriers(ctx, s.preference("") == topology.MeshTCP, udp, tcp)
}

func (s *Service) reconcileSeed(addr string) {
	if addr == "" || addr == s.listenAddr {
		return
	}
	s.mu.Lock()
	owner := s.seedOwners[addr]
	udp := s.peers[sessionKey{owner, topology.MeshUDP}]
	tcp := s.peers[sessionKey{owner, topology.MeshTCP}]
	if s.seeding[addr] || s.closed.Load() || udp.healthy() || tcp.healthy() {
		s.mu.Unlock()
		return
	}
	s.seeding[addr] = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		_ = s.DialPeer(s.ctx, addr)
		s.mu.Lock()
		delete(s.seeding, addr)
		s.mu.Unlock()
	}()
}

func (s *Service) tcpCandidates(id string) []string {
	node, _ := s.opts.CRDT.GetNode(id)
	addrs := node.MeshDialAddrs()
	s.mu.RLock()
	if tel := s.telemetry[id]; tel.MeshTCPEndpoint != "" && time.Since(time.Unix(tel.LastSeenUnix, 0)) < 25*time.Second {
		addrs = mergeCandidates(addrs, tel.MeshTCPEndpoint)
	}
	for addr, owner := range s.seedOwners {
		if owner == id {
			addrs = mergeCandidates(addrs, addr)
		}
	}
	s.mu.RUnlock()
	return mergeCandidates(addrs, s.magic.candidatesOf(id)...)
}

// A dial belongs to the service. Callers wait independently, so a short
// request deadline cannot tear down another request's handshake.
type dialAttempt struct {
	skipped bool
	done    chan struct{}
	err     error
}

func (s *Service) prepareAlternative(peer *peerSession, now time.Time) {
	if peer.protocol == topology.MeshUDP {
		s.startDial(sessionKey{peer.nodeID, topology.MeshTCP}, true)
	} else if _, _, ok := s.magic.directAddrOf(peer.nodeID, now); ok {
		s.startDial(sessionKey{peer.nodeID, topology.MeshUDP}, true)
	}
}

func (s *Service) shouldProbeTCP(id string) bool {
	udp := s.sessionFor(sessionKey{id, topology.MeshUDP})
	pref := s.preference(id)
	remote, _ := s.opts.CRDT.GetNode(id)
	// Either end can be behind NAT. Also initiate from this side if the
	// remote peer prefers TCP but cannot dial our advertised addresses.
	if pref == topology.MeshTCP || remote.PreferredTransport(s.opts.Identity.NodeID) == topology.MeshTCP {
		return true
	}
	if udp.needsAlternative() {
		return true
	}
	now := time.Now()
	recentProbe := now.Sub(time.Unix(0, udp.lastProbe.Load())) < time.Second
	return (recentProbe && udp.probeLate(now)) || (pref != topology.MeshUDP && udp.rttMs.Load() > 50)
}

func (s *Service) startDial(key sessionKey, background bool) *dialAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() || !s.peers[key].isClosed() {
		return nil
	}
	if d := s.dialing[key]; d != nil {
		return d
	}
	if background && time.Now().Before(s.retryAt[key]) {
		return nil
	}
	d := &dialAttempt{done: make(chan struct{})}
	s.dialing[key] = d
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		if key.protocol == topology.MeshUDP {
			d.err = s.dialPeerQUIC(ctx, key.nodeID)
		} else {
			if background && s.preference(key.nodeID) != topology.MeshTCP && s.sessionFor(sessionKey{key.nodeID, topology.MeshUDP}) == nil {
				select {
				case <-ctx.Done():
				case <-time.After(fallbackDelay):
				}
			}
			d.skipped = background && !s.shouldProbeTCP(key.nodeID)
			if !d.skipped {
				_, d.err = s.dialTCP(ctx, key.nodeID, s.tcpCandidates(key.nodeID))
			}
		}
		s.mu.Lock()
		delete(s.dialing, key)
		if d.err != nil {
			s.retryAt[key] = time.Now().Add(3 * time.Second)
		} else {
			delete(s.retryAt, key)
		}
		s.mu.Unlock()
		if s.liveSession(key.nodeID) == nil {
			s.magic.setSessionError(key.nodeID, d.err)
		}
		close(d.done)
	}()
	return d
}

func (s *Service) dialProtocol(ctx context.Context, key sessionKey) error {
	var d *dialAttempt
	for {
		d = s.startDial(key, false)
		if d == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return net.ErrClosed
		case <-d.done:
		}
		// A background probe skipped after UDP recovery cannot satisfy a TCP pin.
		if !d.skipped {
			break
		}
	}

	if s.sessionFor(key).healthy() {
		return nil
	}
	if d != nil && d.err != nil {
		return d.err
	}
	return errors.New("transport: mesh session unavailable")
}

func (s *Service) OpenStream(ctx context.Context, id string) (net.Conn, error) {
	return s.OpenStreamWithTransport(ctx, id, "")
}

// A connection pin is strict on each hop. An unpinned stream uses the
// node's preferred healthy carrier and may fail over before opening.
func (s *Service) OpenStreamWithTransport(ctx context.Context, id string, protocol topology.MeshTransport) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.closed.Load() || s.quicTransport == nil {
		return nil, net.ErrClosed
	}
	if id == "" || id == s.opts.Identity.NodeID || !protocol.Valid() {
		return nil, errors.New("transport: invalid peer or protocol")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pinned := protocol == topology.MeshTCP || protocol == topology.MeshUDP
	pick := func() *peerSession {
		if pinned {
			return s.sessionFor(sessionKey{id, protocol})
		}
		return s.liveSession(id)
	}
	if !pinned {
		// Honor a freshly edited preference even before periodic reconciliation.
		// Bound the delay when the preferred path is unreachable.
		pref := s.preference(id)
		if cur := s.liveSession(id); cur != nil && (pref == topology.MeshTCP || pref == topology.MeshUDP) && pref != cur.protocol && s.sessionFor(sessionKey{id, pref}) == nil {
			if d := s.startDial(sessionKey{id, pref}, true); d != nil {
				select {
				case <-d.done:
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(fallbackDelay):
				}
			}
		}
	}
	if sess := pick(); sess.healthy() {
		stream, err := s.openDataStream(ctx, sess, pinned)
		if err == nil || ctx.Err() != nil {
			return stream, err
		}
		sess.close()
	}
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var err error
	if pinned {
		err = s.dialProtocol(dialCtx, sessionKey{id, protocol})
	} else {
		err = raceCarriers(dialCtx, s.preference(id) == topology.MeshTCP,
			func(c context.Context) error { return s.dialProtocol(c, sessionKey{id, topology.MeshUDP}) },
			func(c context.Context) error { return s.dialProtocol(c, sessionKey{id, topology.MeshTCP}) })
	}
	if sess := pick(); sess.healthy() {
		return s.openDataStream(ctx, sess, pinned)
	}
	if err == nil {
		err = net.ErrClosed
	}
	return nil, err
}
