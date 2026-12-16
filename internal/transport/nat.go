package transport

import (
	"context"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	gonat "github.com/libp2p/go-nat"
	"github.com/pion/stun/v3"

	"portrait/internal/topology"
)

var defaultSTUNServers = []string{
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
	"stun1.l.google.com:19302",
}

// NATInfo is the locally observed network position of this node.
type NATInfo struct {
	Type           topology.MeshNATType
	PublicEndpoint string
	TCPEndpoint    string
	LocalEndpoint  string
	UDPPort        int
	PortMapping    string
	// Uplink is the physical interface the mesh socket is pinned to when a
	// VPN or proxy TUN owns the default route; empty otherwise.
	Uplink        string
	BehindNAT     bool
	STUNReachable bool
	UpdatedAt     time.Time
}

type stunResult struct {
	server string
	addr   *net.UDPAddr
	err    error
}

func (s *Service) handleSTUNPacket(data []byte) {
	if !stun.IsMessage(data) {
		return
	}
	var msg stun.Message
	if err := stun.Decode(data, &msg); err != nil || msg.Type != stun.BindingSuccess {
		return
	}
	var mapped stun.XORMappedAddress
	if err := mapped.GetFrom(&msg); err != nil {
		return
	}
	s.stunMu.Lock()
	ch := s.stunPending[msg.TransactionID]
	delete(s.stunPending, msg.TransactionID)
	s.stunMu.Unlock()
	if ch == nil {
		return
	}
	ip := make(net.IP, len(mapped.IP))
	copy(ip, mapped.IP)
	select {
	case ch <- stunResult{addr: &net.UDPAddr{IP: ip, Port: mapped.Port}}:
	default:
	}
}

func (s *Service) querySTUN(ctx context.Context, server string) stunResult {
	if s.magic == nil {
		return stunResult{server: server, err: errors.New("udp transport not started")}
	}
	dst, err := net.ResolveUDPAddr("udp4", server)
	if err != nil {
		return stunResult{server: server, err: err}
	}
	if isIgnoredInterfaceIP(dst.IP) {
		return stunResult{server: server, err: errors.New("stun server resolved to an excluded address")}
	}
	req, err := stun.Build(stun.TransactionID, stun.BindingRequest)
	if err != nil {
		return stunResult{server: server, err: err}
	}
	ch := make(chan stunResult, 1)
	s.stunMu.Lock()
	s.stunPending[req.TransactionID] = ch
	s.stunMu.Unlock()
	defer func() {
		s.stunMu.Lock()
		delete(s.stunPending, req.TransactionID)
		s.stunMu.Unlock()
	}()

	if err := s.magic.writeRaw(req.Raw, dst); err != nil {
		return stunResult{server: server, err: err}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	select {
	case res := <-ch:
		res.server = server
		return res
	case <-probeCtx.Done():
		return stunResult{server: server, err: probeCtx.Err()}
	}
}

func (s *Service) refreshNAT(ctx context.Context) {
	if s.magic == nil {
		return
	}
	s.natRefresh.Lock()
	defer s.natRefresh.Unlock()

	localAddr := s.magic.LocalAddr().(*net.UDPAddr)
	localCandidates := localUDPCandidates(localAddr)

	servers := s.opts.STUNServers
	if len(servers) == 0 {
		servers = defaultSTUNServers
	}
	results := make([]stunResult, len(servers))
	done := make(chan struct {
		idx int
		res stunResult
	}, len(servers))
	for i, server := range servers {
		i, server := i, server
		go func() {
			done <- struct {
				idx int
				res stunResult
			}{idx: i, res: s.querySTUN(ctx, server)}
		}()
	}
	for range servers {
		select {
		case item := <-done:
			results[item.idx] = item.res
		case <-ctx.Done():
			return
		}
	}

	successes := 0
	for _, res := range results {
		if res.err == nil && res.addr != nil {
			successes++
		}
	}

	info := classifyNAT(localCandidates, localAddr.Port, results)
	info.UDPPort = localAddr.Port
	if len(localCandidates) > 0 {
		info.LocalEndpoint = localCandidates[0]
	}
	info.UpdatedAt = time.Now()

	s.netMu.Lock()
	prev := s.natInfo
	info = stabilizeNATInfo(prev, info, successes)
	if info.Type == topology.MeshNATUnknown {
		if natType := classifyObserved(s.observedBy, localCandidates, localAddr.Port); natType != topology.MeshNATUnknown {
			info.Type = natType
			info.BehindNAT = natType != topology.MeshNATPublic
		}
	}
	if prev.PortMapping != "" {
		info.PortMapping = prev.PortMapping
	}
	if info.PublicEndpoint == "" && prev.PublicEndpoint != "" {
		info.PublicEndpoint = prev.PublicEndpoint
	}
	info.Uplink = prev.Uplink
	info.TCPEndpoint = prev.TCPEndpoint
	s.natInfo = info
	extra := make([]string, 0, 1+len(s.observedEndpoints))
	if info.PublicEndpoint != "" {
		extra = append(extra, info.PublicEndpoint)
	}
	extra = append(extra, s.observedEndpoints...)
	s.candidates = mergeCandidates(localCandidates, extra...)
	s.netMu.Unlock()

	if s.opts.OnNATInfo != nil {
		s.opts.OnNATInfo(info)
	}
	s.updateLocalTelemetryCandidates()
	s.notifyStatus()
}

func stabilizeNATInfo(previous, current NATInfo, successes int) NATInfo {
	if successes == 0 && previous.Type != "" && previous.Type != topology.MeshNATUnknown {
		current.Type = previous.Type
		current.BehindNAT = previous.BehindNAT
		current.STUNReachable = previous.STUNReachable
		if current.PublicEndpoint == "" {
			current.PublicEndpoint = previous.PublicEndpoint
		}
		return current
	}
	if successes == 1 && current.Type == topology.MeshNATUnknown &&
		previous.Type != "" && previous.Type != topology.MeshNATUnknown {
		current.Type = previous.Type
		current.BehindNAT = previous.BehindNAT
		current.STUNReachable = true
	}
	return current
}

func (s *Service) mappingLoop(ctx context.Context) {
	defer s.wg.Done()
	if s.magic == nil {
		return
	}
	localAddr := s.magic.LocalAddr().(*net.UDPAddr)
	if localAddr.IP != nil && localAddr.IP.IsLoopback() {
		return
	}
	s.tryPortMapping(ctx)
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tryPortMapping(ctx)
		}
	}
}

func (s *Service) tryPortMapping(ctx context.Context) {
	if s.magic == nil {
		return
	}
	port := s.magic.LocalAddr().(*net.UDPAddr).Port
	if port <= 0 {
		return
	}
	discoverCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	gw, err := gonat.DiscoverGateway(discoverCtx)
	if err != nil || gw == nil {
		return
	}
	// Gateways may assign different external ports for the same internal
	// listener. STUN and the UDP relay must only see the UDP mapping.
	udpPort, udpErr := gw.AddPortMapping(discoverCtx, "udp", port, "portrait-mesh", 20*time.Minute)
	tcpPort, tcpErr := gw.AddPortMapping(discoverCtx, "tcp", port, "portrait-mesh", 20*time.Minute)
	if udpErr != nil && tcpErr != nil {
		return
	}
	extIP, err := gw.GetExternalAddress()
	if err != nil || extIP == nil {
		return
	}
	s.netMu.Lock()
	s.natInfo.PortMapping = strings.ToLower(gw.Type())
	if udpErr == nil && udpPort > 0 {
		endpoint := net.JoinHostPort(extIP.String(), strconv.Itoa(udpPort))
		if s.natInfo.PublicEndpoint == "" {
			s.natInfo.PublicEndpoint = endpoint
		}
		s.candidates = mergeCandidates(s.candidates, endpoint)
	}
	if tcpErr == nil && tcpPort > 0 {
		s.natInfo.TCPEndpoint = net.JoinHostPort(extIP.String(), strconv.Itoa(tcpPort))
	}
	s.netMu.Unlock()
	s.updateLocalTelemetryCandidates()
	s.notifyStatus()
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if isIgnoredInterfaceIP(ip) {
		return false
	}
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

// classifyObserved derives the NAT type from the reflexive endpoints peers
// reported. It mirrors classifyNAT, with peers acting as STUN servers.
func classifyObserved(observedBy map[string]string, localCandidates []string, localPort int) topology.MeshNATType {
	if len(observedBy) == 0 {
		return topology.MeshNATUnknown
	}
	local := make(map[string]struct{}, len(localCandidates))
	for _, candidate := range localCandidates {
		local[candidate] = struct{}{}
	}
	distinct := make(map[string]struct{}, len(observedBy))
	for _, endpoint := range observedBy {
		distinct[endpoint] = struct{}{}
		host, rawPort, err := net.SplitHostPort(endpoint)
		if err != nil {
			continue
		}
		if _, ok := local[endpoint]; ok && isPublicIP(net.ParseIP(host)) && rawPort == strconv.Itoa(localPort) {
			return topology.MeshNATPublic
		}
	}
	switch {
	case len(distinct) > 1:
		return topology.MeshNATSymmetric
	case len(observedBy) >= 2:
		return topology.MeshNATCone
	default:
		return topology.MeshNATBehind
	}
}

func classifyNAT(localCandidates []string, localPort int, results []stunResult) NATInfo {
	info := NATInfo{Type: topology.MeshNATUnknown, BehindNAT: true}
	valid := make([]*net.UDPAddr, 0, len(results))
	for _, res := range results {
		if res.err == nil && res.addr != nil && res.addr.IP != nil && res.addr.Port > 0 {
			valid = append(valid, res.addr)
		}
	}
	if len(valid) == 0 {
		for _, candidate := range localCandidates {
			host, _, err := net.SplitHostPort(candidate)
			if err == nil && isPublicIP(net.ParseIP(host)) {
				info.Type = topology.MeshNATPublic
				info.BehindNAT = false
				info.PublicEndpoint = candidate
				return info
			}
		}
		return info
	}

	info.STUNReachable = true
	info.PublicEndpoint = valid[0].String()

	localSet := make(map[string]struct{}, len(localCandidates))
	for _, c := range localCandidates {
		localSet[c] = struct{}{}
	}
	if _, matchesLocal := localSet[valid[0].String()]; matchesLocal && isPublicIP(valid[0].IP) && valid[0].Port == localPort {
		info.Type = topology.MeshNATPublic
		info.BehindNAT = false
		return info
	}
	if len(valid) == 1 {
		return info
	}
	first := valid[0].String()
	for _, addr := range valid[1:] {
		if addr.String() != first {
			info.Type = topology.MeshNATSymmetric
			info.BehindNAT = true
			return info
		}
	}
	info.Type = topology.MeshNATCone
	info.BehindNAT = true
	return info
}

func localUDPCandidates(bindAddr *net.UDPAddr) []string {
	if bindAddr == nil || bindAddr.Port <= 0 {
		return nil
	}
	if bindAddr.IP != nil && !bindAddr.IP.IsUnspecified() {
		return []string{net.JoinHostPort(bindAddr.IP.String(), strconv.Itoa(bindAddr.Port))}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var priv, pub []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			default:
				continue
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() || ip4.IsMulticast() || isIgnoredInterfaceIP(ip4) {
				continue
			}
			hp := net.JoinHostPort(ip4.String(), strconv.Itoa(bindAddr.Port))
			if _, ok := seen[hp]; ok {
				continue
			}
			seen[hp] = struct{}{}
			if isPublicIP(ip4) {
				pub = append(pub, hp)
			} else {
				priv = append(priv, hp)
			}
		}
	}
	sort.Strings(priv)
	sort.Strings(pub)
	return append(priv, pub...)
}

func mergeCandidates(local []string, extra ...string) []string {
	seen := make(map[string]struct{}, len(local)+len(extra))
	out := make([]string, 0, len(local)+len(extra))
	for _, list := range [][]string{local, extra} {
		for _, raw := range list {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}
