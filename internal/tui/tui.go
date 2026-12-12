// Package tui is Portrait's terminal UI: machines, connections and the
// latency matrix of the mesh, with one-key shells into any machine.
package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"portrait/internal/cli"
	"portrait/internal/topology"
)

const refreshEvery = 2 * time.Second

type view int

const (
	viewMachines view = iota
	viewConnections
	viewLatency
)

var viewNames = []string{"Machines", "Connections", "Latency"}

// Options wires the UI to a running node.
type Options struct {
	// Fetch returns the node's current snapshot.
	Fetch func(context.Context) (topology.Snapshot, error)
	// Shell returns the command that opens an interactive shell on a node.
	Shell func(nodeID string) *exec.Cmd
}

// Model is the Bubble Tea model.
type Model struct {
	opts    Options
	snap    topology.Snapshot
	loaded  bool
	err     error
	view    view
	cursor  int
	width   int
	height  int
	notice  string
	pending string
}

type snapMsg struct {
	snap topology.Snapshot
	err  error
}

type tickMsg struct{}

type shellDoneMsg struct {
	name string
	err  error
}

// New returns a model ready to run.
func New(opts Options) Model { return Model{opts: opts, width: 100, height: 30} }

// Run starts the UI in the alternate screen until the user quits.
func Run(opts Options) error {
	_, err := tea.NewProgram(New(opts), tea.WithAltScreen()).Run()
	return err
}

func (m Model) fetch() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snap, err := m.opts.Fetch(ctx)
		return snapMsg{snap: snap, err: err}
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return tea.Batch(m.fetch(), tick()) }

func (m Model) nodes() []topology.Node { return cli.SortedNodes(m.snap) }

func (m Model) rows() int {
	if m.view == viewConnections {
		return len(m.snap.Wires)
	}
	return len(m.snap.Nodes)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case snapMsg:
		m.err = msg.err
		if msg.err == nil {
			m.snap, m.loaded = msg.snap, true
		}
		m.cursor = clamp(m.cursor, m.rows())
	case tickMsg:
		return m, tea.Batch(m.fetch(), tick())
	case shellDoneMsg:
		m.pending = ""
		if msg.err != nil {
			m.notice = fmt.Sprintf("%s: %v", msg.name, msg.err)
		} else {
			m.notice = "Back from " + msg.name
		}
		return m, m.fetch()
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c", "esc":
		return m, tea.Quit
	case "tab", "right", "l":
		m.view, m.cursor = (m.view+1)%3, 0
	case "shift+tab", "left", "h":
		m.view, m.cursor = (m.view+2)%3, 0
	case "1", "2", "3":
		m.view, m.cursor = view(msg.String()[0]-'1'), 0
	case "up", "k":
		m.cursor = clamp(m.cursor-1, m.rows())
	case "down", "j":
		m.cursor = clamp(m.cursor+1, m.rows())
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = clamp(m.rows()-1, m.rows())
	case "r":
		m.notice = ""
		return m, m.fetch()
	case "enter", "s":
		return m.openShell()
	}
	return m, nil
}

func (m Model) openShell() (tea.Model, tea.Cmd) {
	if m.view == viewConnections || m.opts.Shell == nil {
		return m, nil
	}
	nodes := m.nodes()
	if m.cursor >= len(nodes) {
		return m, nil
	}
	node := nodes[m.cursor]
	if !cli.Online(m.snap, node.ID) || !hasService(m.snap, node.ID, "shell") {
		m.notice = node.Name + " does not accept remote shells right now"
		return m, nil
	}
	m.pending = node.Name
	return m, tea.ExecProcess(m.opts.Shell(node.ID), func(err error) tea.Msg {
		return shellDoneMsg{name: node.Name, err: err}
	})
}

func hasService(snap topology.Snapshot, nodeID, name string) bool {
	for _, svc := range snap.Telemetry[nodeID].Services {
		if svc == name {
			return true
		}
	}
	return false
}

func clamp(v, n int) int {
	if n <= 0 || v < 0 {
		return 0
	}
	if v >= n {
		return n - 1
	}
	return v
}

var (
	accent   = lipgloss.AdaptiveColor{Light: "#18181b", Dark: "#f4f4f5"}
	muted    = lipgloss.AdaptiveColor{Light: "#71717a", Dark: "#71717a"}
	good     = lipgloss.Color("#22c55e")
	fair     = lipgloss.Color("#f59e0b")
	bad      = lipgloss.Color("#ef4444")
	title    = lipgloss.NewStyle().Bold(true).Foreground(accent)
	dim      = lipgloss.NewStyle().Foreground(muted)
	tabOn    = lipgloss.NewStyle().Bold(true).Foreground(accent).Underline(true)
	tabOff   = lipgloss.NewStyle().Foreground(muted)
	selected = lipgloss.NewStyle().Reverse(true)
	head     = lipgloss.NewStyle().Foreground(muted)
)

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(m.header())
	b.WriteString("\n\n")
	if !m.loaded {
		if m.err != nil {
			b.WriteString(lipgloss.NewStyle().Foreground(bad).Render(m.err.Error()))
		} else {
			b.WriteString(dim.Render("Connecting to the local node..."))
		}
		b.WriteString("\n")
		return b.String()
	}
	switch m.view {
	case viewMachines:
		b.WriteString(m.machines())
	case viewConnections:
		b.WriteString(m.connections())
	case viewLatency:
		b.WriteString(m.latency())
	}
	b.WriteString("\n")
	b.WriteString(m.footer())
	return b.String()
}

func (m Model) header() string {
	up := 0
	for _, node := range m.snap.Nodes {
		if cli.Online(m.snap, node.ID) {
			up++
		}
	}
	name := m.snap.Config.NetworkName
	if name == "" {
		name = "Portrait"
	}
	parts := []string{title.Render("◆ " + name)}
	if m.loaded {
		parts = append(parts, dim.Render(fmt.Sprintf("%d/%d online", up, len(m.snap.Nodes))))
		if m.snap.Mesh != nil {
			nat := string(m.snap.Mesh.Self.NATType)
			if m.snap.Mesh.Self.Uplink != "" {
				nat += " via " + m.snap.Mesh.Self.Uplink
			}
			parts = append(parts, dim.Render("NAT "+nat))
		}
	}
	if m.err != nil && m.loaded {
		parts = append(parts, lipgloss.NewStyle().Foreground(bad).Render("stale: "+m.err.Error()))
	}
	tabs := make([]string, len(viewNames))
	for i, label := range viewNames {
		text := fmt.Sprintf("%d %s", i+1, label)
		if view(i) == m.view {
			tabs[i] = tabOn.Render(text)
		} else {
			tabs[i] = tabOff.Render(text)
		}
	}
	return strings.Join(parts, dim.Render("  ·  ")) + "\n" + strings.Join(tabs, "   ")
}

func (m Model) footer() string {
	keys := "↑↓ select · tab switch view · r refresh · q quit"
	if m.view != viewConnections {
		keys = "↑↓ select · enter shell · tab switch view · r refresh · q quit"
	}
	line := dim.Render(keys)
	if m.pending != "" {
		line = dim.Render("Opening a shell on " + m.pending + "...")
	} else if m.notice != "" {
		line = m.notice + dim.Render("   "+keys)
	}
	return line
}

// cell pads or truncates s to exactly w display columns.
func cell(s string, w int) string {
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-ansi.StringWidth(s))
}

func latencyStyle(d time.Duration) lipgloss.Style {
	switch {
	case d <= 0:
		return dim
	case d <= 50*time.Millisecond:
		return lipgloss.NewStyle().Foreground(good)
	case d <= 150*time.Millisecond:
		return lipgloss.NewStyle().Foreground(fair)
	default:
		return lipgloss.NewStyle().Foreground(bad)
	}
}

func (m Model) table(widths []int, header []string, rows [][]string, styles [][]lipgloss.Style) string {
	var b strings.Builder
	line := func(cols []string, colStyles []lipgloss.Style, base lipgloss.Style, sel bool) {
		out := make([]string, len(cols))
		for i, col := range cols {
			text := cell(col, widths[i])
			if sel {
				out[i] = text
				continue
			}
			style := base
			if colStyles != nil && i < len(colStyles) {
				style = colStyles[i]
			}
			out[i] = style.Render(text)
		}
		row := "  " + strings.Join(out, "  ")
		if sel {
			row = selected.Render(" ▸" + strings.Join(out, "  ") + " ")
		}
		b.WriteString(row + "\n")
	}
	line(header, nil, head, false)
	for i, row := range rows {
		var st []lipgloss.Style
		if i < len(styles) {
			st = styles[i]
		}
		line(row, st, lipgloss.NewStyle(), i == m.cursor)
	}
	return b.String()
}

func (m Model) machines() string {
	widths := []int{18, 16, 22, 9, 10, 12}
	var rows [][]string
	var styles [][]lipgloss.Style
	plain := lipgloss.NewStyle()
	for _, node := range m.nodes() {
		up := cli.Online(m.snap, node.ID)
		dot := lipgloss.NewStyle().Foreground(good).Render("●")
		if !up {
			dot = dim.Render("○")
		}
		name := node.Name
		if node.ID == m.snap.SelfID {
			name += " (this)"
		}
		path := cli.PathTo(m.snap, node.ID)
		mode := path.String()
		if !up {
			mode = "offline"
		}
		nat := m.snap.Telemetry[node.ID].NATType
		if node.ID == m.snap.SelfID && m.snap.Mesh != nil {
			nat = string(m.snap.Mesh.Self.NATType)
		}
		services := strings.Join(m.snap.Telemetry[node.ID].Services, ",")
		rows = append(rows, []string{dot + " " + name, node.MeshIP, mode, path.Latency(), nat, services})
		rowStyle := plain
		if !up {
			rowStyle = dim
		}
		styles = append(styles, []lipgloss.Style{rowStyle, dim, rowStyle, latencyStyle(path.RTT), dim, dim})
	}
	return m.table(widths, []string{"MACHINE", "MESH IP", "PATH", "LATENCY", "NAT", "SERVICES"}, rows, styles)
}

func (m Model) connections() string {
	if len(m.snap.Wires) == 0 {
		return dim.Render("  No connections yet. Drag a cable between two machines in the web UI.") + "\n"
	}
	names := cli.NodeNames(m.snap)
	ports := make(map[string]topology.Port, len(m.snap.Ports))
	for _, port := range m.snap.Ports {
		ports[port.ID] = port
	}
	widths := []int{14, 30, 30, 22}
	var rows [][]string
	var styles [][]lipgloss.Style
	for _, wire := range m.snap.Wires {
		listener, service := ports[wire.SourcePortID], ports[wire.TargetPortID]
		from := names[wire.TargetNodeID] + " " + service.TargetAddr
		if service.Kind == topology.PortDirectExit {
			from = names[wire.TargetNodeID] + " internet"
		}
		to := names[wire.SourceNodeID] + " " + listener.ListenAddr
		traffic := cli.WireTraffic(m.snap, wire.ID)
		state, style := "idle", dim
		switch {
		case !wire.Enabled:
			state = "disabled"
		case traffic.UplinkRateBps > 0 || traffic.DownlinkRateBps > 0:
			state = fmt.Sprintf("↑%s ↓%s", rate(traffic.UplinkRateBps), rate(traffic.DownlinkRateBps))
			style = lipgloss.NewStyle().Foreground(good)
		case traffic.LastError != "":
			state, style = strings.TrimPrefix(traffic.LastError, "overlay: "), lipgloss.NewStyle().Foreground(bad)
		}
		name := wire.Name
		if name == "" {
			name = "-"
		}
		rows = append(rows, []string{name, from, "→ " + to, state})
		styles = append(styles, []lipgloss.Style{lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle(), style})
	}
	return m.table(widths, []string{"NAME", "SERVICE", "ACCESS AT", "STATUS"}, rows, styles)
}

func rate(bps int64) string {
	switch {
	case bps >= 1<<20:
		return fmt.Sprintf("%.1fM/s", float64(bps)/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0fK/s", float64(bps)/(1<<10))
	default:
		return fmt.Sprintf("%dB/s", bps)
	}
}

func (m Model) latency() string {
	nodes := m.nodes()
	const first, col = 18, 11
	var b strings.Builder
	b.WriteString(head.Render(cell("  from \\ to", first+2)))
	for _, node := range nodes {
		b.WriteString(head.Render(cell(node.Name, col)))
	}
	b.WriteString("\n")
	for i, from := range nodes {
		label := cell(from.Name, first)
		if i == m.cursor {
			b.WriteString(selected.Render(" ▸" + label))
		} else {
			b.WriteString("  " + label)
		}
		for _, to := range nodes {
			if from.ID == to.ID {
				b.WriteString(dim.Render(cell("·", col)))
				continue
			}
			rtt := cli.PairRTT(m.snap, from.ID, to.ID)
			text := "-"
			if rtt > 0 {
				text = fmt.Sprintf("%dms", rtt.Milliseconds())
			}
			b.WriteString(latencyStyle(rtt).Render(cell(text, col)))
		}
		b.WriteString("\n")
	}
	return b.String()
}
