package transport

import (
	"context"
	"maps"
	"net/netip"
	"slices"
	"time"

	tun "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/control"
	"github.com/sagernet/sing/common/logger"
	"github.com/sagernet/sing/common/x/list"
)

func (s *Service) wakeRoam() {
	select {
	case s.roamWake <- struct{}{}:
	default:
	}
}

func (s *Service) startRoamMonitor(ctx context.Context) {
	if s.opts.DisableRoamMonitor {
		return
	}
	monitor, err := tun.NewNetworkUpdateMonitor(logger.NOP())
	if err != nil {
		return
	}
	element := monitor.RegisterCallback(s.wakeRoam)
	if err := monitor.Start(); err != nil {
		monitor.UnregisterCallback(element)
		_ = monitor.Close()
		return
	}

	finder := control.NewDefaultInterfaceFinder()
	ifMonitor, err := tun.NewDefaultInterfaceMonitor(monitor, logger.NOP(), tun.DefaultInterfaceMonitorOptions{
		InterfaceFinder: finder,
	})
	var ifElement *list.Element[tun.DefaultInterfaceUpdateCallback]
	if err == nil {
		ifElement = ifMonitor.RegisterCallback(func(*control.Interface, int) {
			s.wakeRoam()
		})
		if startErr := ifMonitor.Start(); startErr != nil {
			ifMonitor.UnregisterCallback(ifElement)
			_ = ifMonitor.Close()
			ifMonitor = nil
			ifElement = nil
		}
	}

	s.roamMu.Lock()
	s.roamMonitor = monitor
	s.roamCallback = element
	s.ifFinder = finder
	s.ifMonitor = ifMonitor
	s.ifCallback = ifElement
	s.roamMu.Unlock()

	s.wg.Add(1)
	go s.roamLoop(ctx, s.snapshotNetwork())
}

func (s *Service) stopRoamMonitor() {
	s.roamMu.Lock()
	monitor := s.roamMonitor
	element := s.roamCallback
	ifMonitor := s.ifMonitor
	ifElement := s.ifCallback
	s.roamMonitor = nil
	s.roamCallback = nil
	s.ifFinder = nil
	s.ifMonitor = nil
	s.ifCallback = nil
	s.roamMu.Unlock()
	if ifMonitor != nil {
		if ifElement != nil {
			ifMonitor.UnregisterCallback(ifElement)
		}
		_ = ifMonitor.Close()
	}
	if monitor != nil {
		if element != nil {
			monitor.UnregisterCallback(element)
		}
		_ = monitor.Close()
	}
}

func (s *Service) roamLoop(ctx context.Context, previous networkSnapshot) {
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
			if current := s.snapshotNetwork(); !current.equal(previous) {
				previous = current
				s.RefreshNetwork(ctx)
			}
		}
	}
}

type networkSnapshot struct {
	defaultIndex int
	uplinkIndex  int
	interfaces   map[int]control.Interface
}

func (snapshot networkSnapshot) equal(other networkSnapshot) bool {
	return snapshot.defaultIndex == other.defaultIndex &&
		snapshot.uplinkIndex == other.uplinkIndex &&
		maps.EqualFunc(snapshot.interfaces, other.interfaces, control.Interface.Equals)
}

func (s *Service) snapshotNetwork() networkSnapshot {
	def, finder := s.defaultInterface()
	_ = finder.Update()
	uplink := pickUplink(def, finder)
	return snapshotInterfaces(def, uplink, finder.Interfaces())
}

func snapshotInterfaces(def, uplink *control.Interface, interfaces []control.Interface) networkSnapshot {
	snapshot := networkSnapshot{interfaces: make(map[int]control.Interface, len(interfaces))}
	if def != nil {
		snapshot.defaultIndex = def.Index
	}
	if uplink != nil {
		snapshot.uplinkIndex = uplink.Index
	}
	for _, iface := range interfaces {
		iface.HardwareAddr = slices.Clone(iface.HardwareAddr)
		iface.Addresses = slices.Clone(iface.Addresses)
		slices.SortFunc(iface.Addresses, netip.Prefix.Compare)
		snapshot.interfaces[iface.Index] = iface
	}
	return snapshot
}

func timerChan(t *time.Timer) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}
