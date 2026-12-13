package transport

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

const (
	discoTypePing = "ping"
	discoTypePong = "pong"
	discoAAD      = "portrait-disco-v1"
	discoNonceLen = 12
	discoTxLen    = 12
)

type discoMessage struct {
	Type     string `json:"t"`
	TxID     string `json:"tx"`
	From     string `json:"from"`
	Observed string `json:"obs,omitempty"`
}

type pendingDisco struct {
	addr   string
	sentAt time.Time
	waiter chan discoPongResult
}

type discoPongResult struct {
	peerID   string
	addr     *net.UDPAddr
	observed string
	rtt      time.Duration
}

func newDiscoAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Service) sealDisco(msg discoMessage) ([]byte, error) {
	plain, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, discoNonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 1+discoNonceLen, 1+discoNonceLen+len(plain)+s.discoAEAD.Overhead())
	out[0] = pktDisco
	copy(out[1:], nonce)
	out = s.discoAEAD.Seal(out, nonce, plain, []byte(discoAAD))
	return out, nil
}

func (s *Service) openDisco(packet []byte) (discoMessage, error) {
	var msg discoMessage
	if len(packet) < 1+discoNonceLen+s.discoAEAD.Overhead() || packet[0] != pktDisco {
		return msg, errors.New("transport: malformed disco packet")
	}
	nonce := packet[1 : 1+discoNonceLen]
	plain, err := s.discoAEAD.Open(nil, nonce, packet[1+discoNonceLen:], []byte(discoAAD))
	if err != nil {
		return msg, err
	}
	if err := json.Unmarshal(plain, &msg); err != nil {
		return msg, err
	}
	if msg.From == "" || msg.TxID == "" {
		return msg, errors.New("transport: incomplete disco message")
	}
	return msg, nil
}

func randomTxID() string {
	var b [discoTxLen]byte
	_, _ = io.ReadFull(rand.Reader, b[:])
	return hex.EncodeToString(b[:])
}

func (s *Service) sendDiscoPing(addr *net.UDPAddr, waiter chan discoPongResult) (string, error) {
	if addr == nil || s.magic == nil {
		return "", errors.New("transport: udp not ready")
	}
	txID := randomTxID()
	pkt, err := s.sealDisco(discoMessage{
		Type: discoTypePing,
		TxID: txID,
		From: s.opts.Identity.NodeID,
	})
	if err != nil {
		return "", err
	}
	now := time.Now()
	s.discoMu.Lock()
	if len(s.discoPending) > 256 {
		for k, p := range s.discoPending {
			if now.Sub(p.sentAt) > 15*time.Second {
				delete(s.discoPending, k)
			}
		}
	}
	s.discoPending[txID] = pendingDisco{
		addr:   addr.String(),
		sentAt: now,
		waiter: waiter,
	}
	s.discoMu.Unlock()

	if err := s.magic.writeRaw(pkt, addr); err != nil {
		s.discoMu.Lock()
		delete(s.discoPending, txID)
		s.discoMu.Unlock()
		return "", err
	}
	return txID, nil
}

func (s *Service) handleDiscoPacket(packet []byte, src *net.UDPAddr) {
	msg, err := s.openDisco(packet)
	if err != nil || msg.From == s.opts.Identity.NodeID {
		return
	}
	if s.isPeerDirectBlocked(msg.From) {
		return
	}

	switch msg.Type {
	case discoTypePing:
		pong, err := s.sealDisco(discoMessage{
			Type:     discoTypePong,
			TxID:     msg.TxID,
			From:     s.opts.Identity.NodeID,
			Observed: src.String(),
		})
		if err == nil {
			_ = s.magic.writeRaw(pong, src)
		}
		// Never promote a one-way Ping source to a verified direct path without
		// bidirectional Pong proof (prevents proxy Fake-IP / asymmetric blackholes).
		if !s.magic.ignoredSource(src.IP) && !s.magic.touchVerifiedDirect(msg.From, src, time.Now()) {
			s.maybeReverseProbe(msg.From, src)
		}
		s.notifyStatus()

	case discoTypePong:
		s.discoMu.Lock()
		pending, ok := s.discoPending[msg.TxID]
		if ok {
			delete(s.discoPending, msg.TxID)
		}
		s.discoMu.Unlock()
		if !ok {
			return
		}
		if s.magic.ignoredSource(src.IP) {
			return
		}
		rtt := time.Since(pending.sentAt)
		if rtt <= 0 {
			rtt = time.Millisecond
		}
		s.magic.recordVerifiedDirect(msg.From, src, rtt, true)
		if msg.Observed != "" {
			s.observePublicEndpoint(msg.From, msg.Observed)
		}
		if pending.waiter != nil {
			select {
			case pending.waiter <- discoPongResult{
				peerID:   msg.From,
				addr:     cloneUDPAddr(src),
				observed: msg.Observed,
				rtt:      rtt,
			}:
			default:
			}
		}
		s.notifyStatus()
		if s.liveSession(msg.From) == nil {
			s.ensureSessionAsync(msg.From)
		}
	}
}

func (s *Service) maybeReverseProbe(peerID string, src *net.UDPAddr) {
	if src == nil || s.magic == nil || s.isPeerDirectBlocked(peerID) {
		return
	}
	key := peerID + "|" + src.String()
	now := time.Now()
	s.discoMu.Lock()
	if len(s.reverseProbeAt) > 512 {
		for k, ts := range s.reverseProbeAt {
			if now.Sub(ts) > 10*time.Second {
				delete(s.reverseProbeAt, k)
			}
		}
	}
	if last, ok := s.reverseProbeAt[key]; ok && now.Sub(last) < 500*time.Millisecond {
		s.discoMu.Unlock()
		return
	}
	s.reverseProbeAt[key] = now
	s.discoMu.Unlock()
	_, _ = s.sendDiscoPing(src, nil)
}

// probeAddrSync sends Disco pings to addr until a Pong arrives or ctx expires.
func (s *Service) probeAddrSync(ctx context.Context, addr *net.UDPAddr) (discoPongResult, error) {
	waiter := make(chan discoPongResult, 1)
	if _, err := s.sendDiscoPing(addr, waiter); err != nil {
		return discoPongResult{}, err
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return discoPongResult{}, ctx.Err()
		case <-s.done:
			return discoPongResult{}, net.ErrClosed
		case res := <-waiter:
			return res, nil
		case <-ticker.C:
			_, _ = s.sendDiscoPing(addr, waiter)
		}
	}
}

func (s *Service) probePeerCandidates(peerID string) {
	if s.magic == nil || s.isPeerDirectBlocked(peerID) {
		return
	}
	candidates := s.magic.candidatesOf(peerID)
	if len(candidates) == 0 {
		return
	}
	selfListen := s.ListenAddr()
	s.magic.markProbed(peerID, time.Now())
	for _, raw := range candidates {
		if raw == "" || raw == selfListen {
			continue
		}
		udpAddr, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			continue
		}
		_, _ = s.sendDiscoPing(udpAddr, nil)
	}
}

func (s *Service) sendCallMeMaybe(peerID string) {
	sess := s.liveSession(peerID)
	if sess == nil {
		return
	}
	candidates := s.currentCandidates()
	if len(candidates) == 0 {
		return
	}
	go func() {
		_ = sess.send(controlMessage{
			Type:       ctrlCallMeMaybe,
			Candidates: candidates,
		})
	}()
}
