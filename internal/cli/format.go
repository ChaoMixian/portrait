package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"portrait/internal/topology"
)

// ResolveNode finds a node by name, ID, ID prefix (4+ chars) or mesh IP.
func ResolveNode(snap topology.Snapshot, query string) (topology.Node, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return topology.Node{}, fmt.Errorf("which machine? %s", machineList(snap))
	}
	for _, match := range []func(topology.Node) bool{
		func(n topology.Node) bool { return n.ID == q || n.MeshIP == q },
		func(n topology.Node) bool { return n.Name == q },
		func(n topology.Node) bool { return strings.EqualFold(n.Name, q) },
		func(n topology.Node) bool { return len(q) >= 4 && strings.HasPrefix(n.ID, strings.ToLower(q)) },
		func(n topology.Node) bool { return strings.HasPrefix(strings.ToLower(n.Name), strings.ToLower(q)) },
	} {
		var found []topology.Node
		for _, node := range snap.Nodes {
			if match(node) {
				found = append(found, node)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		default:
			names := make([]string, 0, len(found))
			for _, node := range found {
				names = append(names, fmt.Sprintf("%s (%s)", node.Name, shortID(node.ID)))
			}
			return topology.Node{}, fmt.Errorf("%q matches %s", q, strings.Join(names, ", "))
		}
	}
	return topology.Node{}, fmt.Errorf("no machine matches %q; %s", q, machineList(snap))
}

func machineList(snap topology.Snapshot) string {
	names := make([]string, 0, len(snap.Nodes))
	for _, node := range snap.Nodes {
		names = append(names, node.Name)
	}
	sort.Strings(names)
	return "machines: " + strings.Join(names, ", ")
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// Path describes how this node reaches one machine.
type Path struct {
	Mode  string
	Relay string
	RTT   time.Duration
	Guess bool
}

func (p Path) String() string {
	out := p.Mode
	if p.Relay != "" {
		out += " via " + p.Relay
	}
	return out
}

// Latency renders the RTT, prefixed with ~ when estimated from relay legs.
func (p Path) Latency() string {
	if p.RTT <= 0 {
		return "-"
	}
	prefix := ""
	if p.Guess {
		prefix = "~"
	}
	return fmt.Sprintf("%s%dms", prefix, p.RTT.Milliseconds())
}

// PathTo reports the path from the local node to nodeID.
func PathTo(snap topology.Snapshot, nodeID string) Path {
	if nodeID == snap.SelfID {
		return Path{Mode: "self"}
	}
	names := NodeNames(snap)
	if snap.Mesh == nil {
		return Path{Mode: "unknown"}
	}
	peer, ok := snap.Mesh.Peers[nodeID]
	if !ok || peer.Mode == "" {
		return Path{Mode: "offline"}
	}
	path := Path{Mode: string(peer.Mode), Relay: names[peer.RelayNodeID], RTT: time.Duration(peer.RTTMs) * time.Millisecond}
	if path.RTT <= 0 && peer.RelayNodeID != "" {
		first := snap.Mesh.Peers[peer.RelayNodeID].RTTMs
		second := snap.Telemetry[peer.RelayNodeID].PeerRTTMs[nodeID]
		if first > 0 && second > 0 {
			path.RTT = time.Duration(first+second) * time.Millisecond
			path.Guess = true
		}
	}
	return path
}

// NodeNames maps node IDs to display names.
func NodeNames(snap topology.Snapshot) map[string]string {
	names := make(map[string]string, len(snap.Nodes))
	for _, node := range snap.Nodes {
		names[node.ID] = node.Name
	}
	return names
}

// Online reports whether nodeID is reachable now (the local node always is).
func Online(snap topology.Snapshot, nodeID string) bool {
	return nodeID == snap.SelfID || snap.Telemetry[nodeID].Online
}

// SortedNodes lists the local node first, then the others by name.
func SortedNodes(snap topology.Snapshot) []topology.Node {
	nodes := append([]topology.Node(nil), snap.Nodes...)
	sort.Slice(nodes, func(i, j int) bool {
		if (nodes[i].ID == snap.SelfID) != (nodes[j].ID == snap.SelfID) {
			return nodes[i].ID == snap.SelfID
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes
}

// WriteStatus prints a short summary of the local node and the network.
func WriteStatus(w io.Writer, snap topology.Snapshot) {
	total, up := len(snap.Nodes), 0
	for _, node := range snap.Nodes {
		if Online(snap, node.ID) {
			up++
		}
	}
	fmt.Fprintf(w, "Network   %s  (%d/%d machines online)\n", snap.Config.NetworkName, up, total)
	for _, node := range snap.Nodes {
		if node.ID != snap.SelfID {
			continue
		}
		fmt.Fprintf(w, "Machine   %s  %s  %s\n", node.Name, shortID(node.ID), node.MeshIP)
	}
	if snap.Mesh != nil {
		self := snap.Mesh.Self
		line := string(self.NATType)
		if self.PublicEndpoint != "" {
			line += "  " + self.PublicEndpoint
		}
		if self.Uplink != "" {
			line += "  (pinned to " + self.Uplink + ", bypassing proxy/VPN route)"
		}
		fmt.Fprintf(w, "NAT       %s\n", line)
	}
	fmt.Fprintln(w)
	WriteNodes(w, snap)
}

// WriteNodes prints one row per machine.
func WriteNodes(w io.Writer, snap topology.Snapshot) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MACHINE\tMESH IP\tPATH\tLATENCY\tNETWORK\tSERVICES")
	for _, node := range SortedNodes(snap) {
		tel := snap.Telemetry[node.ID]
		name := node.Name
		if node.ID == snap.SelfID {
			name += " *"
		}
		path := PathTo(snap, node.ID)
		mode := path.String()
		if !Online(snap, node.ID) {
			mode = "offline"
		}
		nat := tel.NATType
		if node.ID == snap.SelfID && snap.Mesh != nil {
			nat = string(snap.Mesh.Self.NATType)
		}
		services := strings.Join(tel.Services, ",")
		if services == "" {
			services = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", name, dash(node.MeshIP), mode, path.Latency(), dash(nat), services)
	}
	_ = tw.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// PairRTT is the latency from one machine to another as reported by the
// machines themselves (the local node uses its live mesh view), falling back
// to the reverse direction. Zero means unknown.
func PairRTT(snap topology.Snapshot, from, to string) time.Duration {
	if from == to {
		return 0
	}
	if from == snap.SelfID {
		if p := PathTo(snap, to); p.RTT > 0 {
			return p.RTT
		}
	}
	if to == snap.SelfID {
		if p := PathTo(snap, from); p.RTT > 0 {
			return p.RTT
		}
	}
	if Online(snap, from) {
		if rtt := snap.Telemetry[from].PeerRTTMs[to]; rtt > 0 {
			return time.Duration(rtt) * time.Millisecond
		}
	}
	if Online(snap, to) {
		if rtt := snap.Telemetry[to].PeerRTTMs[from]; rtt > 0 {
			return time.Duration(rtt) * time.Millisecond
		}
	}
	return 0
}

// ConnectionTraffic sums a connection's counters across every node that reports it.
func ConnectionTraffic(snap topology.Snapshot, connID string) topology.ConnectionTraffic {
	var total topology.ConnectionTraffic
	for _, tel := range snap.Telemetry {
		stats, ok := tel.ConnectionStats[connID]
		if !ok {
			continue
		}
		total.UplinkBytes += stats.UplinkBytes
		total.DownlinkBytes += stats.DownlinkBytes
		total.UplinkRateBps += stats.UplinkRateBps
		total.DownlinkRateBps += stats.DownlinkRateBps
		if stats.LastError != "" && stats.LastErrorUnix >= total.LastErrorUnix {
			total.LastError, total.LastErrorUnix = stats.LastError, stats.LastErrorUnix
		}
	}
	return total
}
