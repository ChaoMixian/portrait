package desktop

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"sort"
)

// NodeStatus is one mesh device as the desktop shell sees it.
type NodeStatus struct {
	ID     string
	Name   string
	MeshIP string
	Online bool
	Self   bool
}

// Status is a periodic snapshot of the local node used for the tray tooltip,
// the tray icon state and notch announcements.
type Status struct {
	Label     string
	Reachable bool
	Nodes     []NodeStatus
}

// notchEvent is announced in the notch island. The WebUI localizes it.
type notchEvent struct {
	Kind   string `json:"kind"`
	NodeID string `json:"nodeId,omitempty"`
	Name   string `json:"name,omitempty"`
	MeshIP string `json:"meshIp,omitempty"`
	Count  int    `json:"count,omitempty"`
	Device string `json:"device,omitempty"`
}

const (
	notchKindOnline  = "online"
	notchKindOffline = "offline"
	notchKindTUNOn   = "tun-on"
	notchKindTUNOff  = "tun-off"
)

// diffNodes reports peers that came online or went offline between two
// snapshots. Several changes of the same direction collapse into one event so
// a reconnecting network does not flood the notch.
func diffNodes(prev map[string]NodeStatus, next []NodeStatus) []notchEvent {
	var online, offline []NodeStatus
	for _, node := range next {
		if node.Self {
			continue
		}
		before, known := prev[node.ID]
		switch {
		case node.Online && (!known || !before.Online):
			if known {
				online = append(online, node)
			}
		case !node.Online && known && before.Online:
			offline = append(offline, node)
		}
	}
	var events []notchEvent
	for _, group := range []struct {
		kind  string
		nodes []NodeStatus
	}{{notchKindOnline, online}, {notchKindOffline, offline}} {
		if len(group.nodes) == 0 {
			continue
		}
		sort.Slice(group.nodes, func(i, j int) bool { return group.nodes[i].Name < group.nodes[j].Name })
		first := group.nodes[0]
		events = append(events, notchEvent{
			Kind:   group.kind,
			NodeID: first.ID,
			Name:   first.Name,
			MeshIP: first.MeshIP,
			Count:  len(group.nodes),
		})
	}
	return events
}

func nodeIndex(nodes []NodeStatus) map[string]NodeStatus {
	index := make(map[string]NodeStatus, len(nodes))
	for _, node := range nodes {
		index[node.ID] = node
	}
	return index
}

// dimIcon scales the alpha of a PNG icon. A dimmed tray icon is the platform
// convention for "not connected" (macOS VPN and network extras do the same).
func dimIcon(raw []byte, factor float64) []byte {
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	bounds := src.Bounds()
	dst := image.NewNRGBA(bounds)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)
	for i := 3; i < len(dst.Pix); i += 4 {
		dst.Pix[i] = uint8(float64(dst.Pix[i]) * factor)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return raw
	}
	return out.Bytes()
}
