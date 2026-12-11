package transport

import (
	"context"
	"time"

	tun "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/logger"
)

func (s *Service) startRoamMonitor(ctx context.Context) {
	if s.opts.DisableRoamMonitor {
		return
	}
	monitor, err := tun.NewNetworkUpdateMonitor(logger.NOP())
	if err != nil {
		return
	}
	element := monitor.RegisterCallback(func() {
		select {
		case s.roamWake <- struct{}{}:
		default:
		}
	})
	if err := monitor.Start(); err != nil {
		monitor.UnregisterCallback(element)
		_ = monitor.Close()
		return
	}
	s.roamMu.Lock()
	s.roamMonitor = monitor
	s.roamCallback = element
	s.roamMu.Unlock()

	s.wg.Add(1)
	go s.roamLoop(ctx)
}

func (s *Service) stopRoamMonitor() {
	s.roamMu.Lock()
	monitor := s.roamMonitor
	element := s.roamCallback
	s.roamMonitor = nil
	s.roamCallback = nil
	s.roamMu.Unlock()
	if monitor != nil {
		if element != nil {
			monitor.UnregisterCallback(element)
		}
		_ = monitor.Close()
	}
}

func (s *Service) roamLoop(ctx context.Context) {
	defer s.wg.Done()
	var timer *time.Timer
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-s.roamWake:
			if timer == nil {
				timer = time.NewTimer(300 * time.Millisecond)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(300 * time.Millisecond)
			}
		case <-timerChan(timer):
			timer = nil
			s.RefreshNetwork(ctx)
		}
	}
}

func timerChan(t *time.Timer) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}
