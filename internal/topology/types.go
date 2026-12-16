package topology

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// MeshTransport selects the encrypted carrier independently of the payload network.
// Empty preserves the default for records from earlier releases.
type MeshTransport string

const (
	MeshAuto MeshTransport = "auto"
	MeshTCP  MeshTransport = "tcp"
	MeshUDP  MeshTransport = "udp"
)

func (m MeshTransport) Valid() bool {
	return m == "" || m == MeshAuto || m == MeshTCP || m == MeshUDP
}

type Node struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version,omitempty"`
	Build          string   `json:"build,omitempty"`
	Commit         string   `json:"commit,omitempty"`
	BuildTime      string   `json:"buildTime,omitempty"`
	PublicKey      []byte   `json:"publicKey,omitempty"`
	MeshIP         string   `json:"meshIp,omitempty"`
	AdvertiseAddrs []string `json:"advertiseAddrs,omitempty"`
	AutoAddrs      []string `json:"autoAddrs,omitempty"`
	IsNAT          bool     `json:"isNat"`
	PosX           float64  `json:"posX"`
	PosY           float64  `json:"posY"`
	Capabilities   []string `json:"capabilities,omitempty"`
	// ShellDisabled stops the node from accepting remote terminal sessions.
	// The node itself enforces it; `--no-shell` overrides it locally.
	ShellDisabled  bool                     `json:"shellDisabled,omitempty"`
	MeshTransport  MeshTransport            `json:"meshTransport,omitempty"`
	PeerTransports map[string]MeshTransport `json:"peerTransports,omitempty"`
}

func (n Node) ValidateTransports() error {
	if !n.MeshTransport.Valid() {
		return errors.New("invalid node mesh transport")
	}
	for id, protocol := range n.PeerTransports {
		if id == "" || id == n.ID || !protocol.Valid() {
			return errors.New("invalid peer mesh transport")
		}
	}
	return nil
}

func (n Node) PreferredTransport(peerID string) MeshTransport {
	if p := n.PeerTransports[peerID]; p == MeshTCP || p == MeshUDP {
		return p
	}
	return n.MeshTransport
}

type NodePosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (n Node) MeshDialAddrs() []string {
	out := make([]string, 0, len(n.AdvertiseAddrs)+len(n.AutoAddrs))
	seen := make(map[string]struct{})
	for _, addr := range append(append([]string(nil), n.AdvertiseAddrs...), n.AutoAddrs...) {
		trimmed := strings.TrimSpace(addr)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// ConnectionMode says what a connection carries.
type ConnectionMode string

const (
	// ConnectionForward makes TargetAddr on the target node reachable at
	// ListenAddr on the listen node.
	ConnectionForward ConnectionMode = "forward"
	// ConnectionProxy serves a SOCKS5/HTTP proxy at ListenAddr on the listen
	// node whose traffic exits to the internet from the target node.
	ConnectionProxy ConnectionMode = "proxy"
)

// Connection carries traffic from a listener on one node to a service or
// internet exit on another (or the same) node.
type Connection struct {
	MeshTransport MeshTransport  `json:"meshTransport,omitempty"`
	ID            string         `json:"id"`
	Name          string         `json:"name,omitempty"`
	Mode          ConnectionMode `json:"mode"`
	ListenNodeID  string         `json:"listenNodeId"`
	ListenAddr    string         `json:"listenAddr"`
	TargetNodeID  string         `json:"targetNodeId"`
	// TargetAddr is the service address on the target node (forward only).
	TargetAddr string `json:"targetAddr,omitempty"`
	// ViaNodeIDs are relay hops in dial order, from the listen node to the
	// target node.
	ViaNodeIDs []string `json:"viaNodeIds,omitempty"`
	Enabled    bool     `json:"enabled"`
}

// Validate checks that the connection is complete and consistent.
func (c Connection) Validate() error {
	if !c.MeshTransport.Valid() {
		return errors.New("invalid connection mesh transport")
	}
	if c.ID == "" {
		return errors.New("connection id is required")
	}
	if c.ListenNodeID == "" || c.TargetNodeID == "" {
		return errors.New("connection needs a listen node and a target node")
	}
	if _, _, err := net.SplitHostPort(c.ListenAddr); err != nil {
		return fmt.Errorf("invalid listen address %q", c.ListenAddr)
	}
	switch c.Mode {
	case ConnectionForward:
		if _, _, err := net.SplitHostPort(c.TargetAddr); err != nil {
			return fmt.Errorf("invalid target address %q", c.TargetAddr)
		}
	case ConnectionProxy:
		if c.TargetAddr != "" {
			return errors.New("proxy connections have no target address")
		}
	default:
		return fmt.Errorf("invalid connection mode %q", c.Mode)
	}
	for _, hop := range c.ViaNodeIDs {
		if hop == "" || hop == c.ListenNodeID || hop == c.TargetNodeID {
			return fmt.Errorf("invalid relay hop %q", hop)
		}
	}
	return nil
}

type NetworkConfig struct {
	NetworkName  string `json:"networkName"`
	PasswordHash string `json:"passwordHash"`
	// MeshCIDR is the IPv4 subnet assigned to mesh TUN addresses. Empty means
	// DefaultMeshCIDR.
	MeshCIDR string `json:"meshCidr,omitempty"`
	// ExcludedRanges lists CIDRs whose addresses are never used as path
	// candidates. Nil means DefaultExcludedRanges; an empty slice excludes
	// nothing.
	ExcludedRanges *[]string `json:"excludedRanges,omitempty"`
	UpdatedAt      int64     `json:"updatedAt"`
}

// DefaultExcludedRanges is excluded from path discovery unless configured
// otherwise (RFC 2544, commonly used for virtual addresses).
var DefaultExcludedRanges = []string{"198.18.0.0/15"}

// DefaultMeshCIDR is the default IPv4 prefix assigned to mesh TUN interfaces
// (RFC 6598 CGNAT space).
const DefaultMeshCIDR = "100.64.0.0/10"

// EffectiveExcludedRanges returns the configured excluded ranges, falling
// back to DefaultExcludedRanges when unset.
func (c NetworkConfig) EffectiveExcludedRanges() []string {
	if c.ExcludedRanges == nil {
		return append([]string(nil), DefaultExcludedRanges...)
	}
	return append([]string(nil), (*c.ExcludedRanges)...)
}

// EffectiveMeshCIDR returns the configured mesh CIDR, falling back to
// DefaultMeshCIDR when unset or invalid.
func (c NetworkConfig) EffectiveMeshCIDR() string {
	if normalized, err := NormalizeMeshCIDR(c.MeshCIDR); err == nil {
		return normalized
	}
	return DefaultMeshCIDR
}

var forbiddenMeshPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// NormalizeMeshCIDR validates and canonicalizes an IPv4 mesh CIDR. An empty
// value resolves to DefaultMeshCIDR.
func NormalizeMeshCIDR(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return DefaultMeshCIDR, nil
	}
	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		return "", fmt.Errorf("invalid mesh CIDR %q", value)
	}
	if !prefix.Addr().Is4() {
		return "", fmt.Errorf("mesh CIDR %q must be IPv4", value)
	}
	prefix = prefix.Masked()
	if prefix.Bits() < 8 || prefix.Bits() > 28 {
		return "", fmt.Errorf("mesh CIDR %q prefix length must be between /8 and /28", value)
	}
	for _, reserved := range forbiddenMeshPrefixes {
		if prefix.Overlaps(reserved) {
			return "", fmt.Errorf("mesh CIDR %q overlaps reserved range %s", value, reserved)
		}
	}
	return prefix.String(), nil
}

// NormalizeCIDRs validates and canonicalizes CIDR strings, dropping blanks and
// duplicates. A bare IP is treated as a single-host prefix.
func NormalizeCIDRs(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		var prefix netip.Prefix
		if strings.Contains(value, "/") {
			parsed, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q", value)
			}
			prefix = parsed.Masked()
		} else {
			addr, err := netip.ParseAddr(value)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q", value)
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		key := prefix.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out, nil
}

type ConnectionTraffic struct {
	UplinkBytes     int64  `json:"uplinkBytes"`
	DownlinkBytes   int64  `json:"downlinkBytes"`
	UplinkRateBps   int64  `json:"uplinkRateBps"`
	DownlinkRateBps int64  `json:"downlinkRateBps"`
	LastError       string `json:"lastError,omitempty"`
	LastErrorUnix   int64  `json:"lastErrorUnix,omitempty"`
}

type NodeTelemetry struct {
	NodeID           string                       `json:"nodeId"`
	Online           bool                         `json:"online"`
	LastSeenUnix     int64                        `json:"lastSeenUnix"`
	PeerRTTMs        map[string]int64             `json:"peerRttMs,omitempty"`
	PeerPaths        map[string]PeerPath          `json:"peerPaths,omitempty"`
	TransportRunning bool                         `json:"transportRunning"`
	TransportError   string                       `json:"transportError,omitempty"`
	ConnectionStats  map[string]ConnectionTraffic `json:"connectionStats,omitempty"`
	TUNDevice        string                       `json:"tunDevice,omitempty"`
	TUNError         string                       `json:"tunError,omitempty"`
	MeshTCPEndpoint  string                       `json:"meshTcpEndpoint,omitempty"`
	MeshUDPPort      int                          `json:"meshUdpPort,omitempty"`
	MeshCandidates   []string                     `json:"meshCandidates,omitempty"`
	NATType          string                       `json:"natType,omitempty"`
	PublicEndpoint   string                       `json:"publicEndpoint,omitempty"`
	PortMapping      string                       `json:"portMapping,omitempty"`
	// Services lists the mesh services this node accepts (e.g. "shell").
	Services []string `json:"services,omitempty"`
	// ShellLocked is set when `--no-shell` forbids terminals regardless of
	// the replicated setting.
	ShellLocked bool `json:"shellLocked,omitempty"`
	// ShellSessions lists terminal sessions currently open on this node.
	ShellSessions []ShellSession `json:"shellSessions,omitempty"`
}

// ShellSession is a live remote terminal on a node.
type ShellSession struct {
	FromNodeID  string `json:"fromNodeId"`
	StartedUnix int64  `json:"startedUnix"`
}

// PeerPath is the gossiped summary of the path a node uses to reach a peer.
type PeerPath struct {
	Transport   string       `json:"transport,omitempty"`
	Mode        MeshPathMode `json:"mode"`
	RelayNodeID string       `json:"relayNodeId,omitempty"`
}

// MeshNATType describes how a node is addressed from the public internet.
type MeshNATType string

const (
	MeshNATPublic    MeshNATType = "public"
	MeshNATCone      MeshNATType = "cone"
	MeshNATSymmetric MeshNATType = "symmetric"
	MeshNATUnknown   MeshNATType = "unknown"
	// MeshNATBehind means a peer saw a translated endpoint but the mapping
	// behaviour (cone vs symmetric) is not yet known.
	MeshNATBehind MeshNATType = "nat"
)

// MeshPathMode is the live transport path between the local node and a peer.
type MeshPathMode string

const (
	MeshPathDirect     MeshPathMode = "direct"
	MeshPathPunching   MeshPathMode = "punching"
	MeshPathRelayed    MeshPathMode = "relayed"
	MeshPathConnecting MeshPathMode = "connecting"
	MeshPathOffline    MeshPathMode = "offline"
)

// MeshSelfStatus describes the local node's network position.
type MeshSelfStatus struct {
	NodeID         string      `json:"nodeId"`
	NATType        MeshNATType `json:"natType"`
	PublicEndpoint string      `json:"publicEndpoint,omitempty"`
	LocalEndpoint  string      `json:"localEndpoint,omitempty"`
	UDPPort        int         `json:"udpPort,omitempty"`
	PortMapping    string      `json:"portMapping,omitempty"`
	Uplink         string      `json:"uplink,omitempty"`
	STUNReachable  bool        `json:"stunReachable"`
	UpdatedAt      int64       `json:"updatedAt,omitempty"`
}

// MeshPeerStatus describes the selected path to one peer.
type MeshPeerStatus struct {
	NodeID          string       `json:"nodeId"`
	Mode            MeshPathMode `json:"mode"`
	Transport       string       `json:"transport,omitempty"`
	Address         string       `json:"address,omitempty"`
	RelayNodeID     string       `json:"relayNodeId,omitempty"`
	RTTMs           int64        `json:"rttMs,omitempty"`
	LastSeenUnix    int64        `json:"lastSeenUnix,omitempty"`
	DirectSinceUnix int64        `json:"directSinceUnix,omitempty"`
	CandidateCount  int          `json:"candidateCount,omitempty"`
	NATType         MeshNATType  `json:"natType,omitempty"`
	PublicEndpoint  string       `json:"publicEndpoint,omitempty"`
	Error           string       `json:"error,omitempty"`
}

// MeshStatus is the local, live view of the mesh data plane.
type MeshStatus struct {
	Self  MeshSelfStatus            `json:"self"`
	Peers map[string]MeshPeerStatus `json:"peers,omitempty"`
}

type Snapshot struct {
	Config      NetworkConfig            `json:"config"`
	Nodes       []Node                   `json:"nodes"`
	Connections []Connection             `json:"connections"`
	Telemetry   map[string]NodeTelemetry `json:"telemetry,omitempty"`
	Mesh        *MeshStatus              `json:"mesh,omitempty"`
	Listeners   *ListenerSettings        `json:"listeners,omitempty"`
	SelfID      string                   `json:"selfId,omitempty"`
}

// ListenerSettings describes the local node's configurable listeners. It is
// local-only and is never replicated through the CRDT.
type ListenerSettings struct {
	UIAddr          string   `json:"uiAddr"`
	MeshAddr        string   `json:"meshAddr"`
	Advertise       []string `json:"advertise,omitempty"`
	UIActiveAddr    string   `json:"uiActiveAddr,omitempty"`
	MeshActiveAddr  string   `json:"meshActiveAddr,omitempty"`
	RestartRequired bool     `json:"restartRequired,omitempty"`
}

// TUNState describes the local machine's TUN toggle, live interface status,
// helper service status, and OS-specific privilege guidance when elevation is required.
type TUNState struct {
	Enabled            bool   `json:"enabled"`
	Active             bool   `json:"active"`
	Device             string `json:"device,omitempty"`
	MeshIP             string `json:"meshIp,omitempty"`
	MeshCIDR           string `json:"meshCidr,omitempty"`
	Error              string `json:"error,omitempty"`
	NeedsPrivilege     bool   `json:"needsPrivilege,omitempty"`
	HasPrivilege       bool   `json:"hasPrivilege"`
	HelperSupported    bool   `json:"helperSupported,omitempty"`
	HelperInstalled    bool   `json:"helperInstalled,omitempty"`
	HelperRunning      bool   `json:"helperRunning,omitempty"`
	HelperVersion      string `json:"helperVersion,omitempty"`
	HelperNeedsUpdate  bool   `json:"helperNeedsUpdate,omitempty"`
	RunningAsRoot      bool   `json:"runningAsRoot,omitempty"`
	Platform           string `json:"platform"`
	ElevationHint      string `json:"elevationHint,omitempty"`
	ElevationCmd       string `json:"elevationCmd,omitempty"`
	HelperUninstallCmd string `json:"helperUninstallCmd,omitempty"`
}
