<div align="center">

<a href="https://github.com/ChaoMixian/portrait"><img src="brand/icon-512.png" width="112" alt="Portrait"></a>

# Portrait

### Private networking for every machine you own.

**One mesh for terminals, files, remote desktops and network-native plugins.**<br>
Create a network on one machine, run one join command on the rest, and every
device gets a private mesh IP. No coordinator, no VPN account, no port forwarding.

[![Version](https://img.shields.io/github/v/tag/ChaoMixian/portrait?label=version&color=111111)](https://github.com/ChaoMixian/portrait/releases)
[![Stars](https://img.shields.io/github/stars/ChaoMixian/portrait?style=flat&color=111111)](https://github.com/ChaoMixian/portrait/stargazers)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)

![macOS](https://img.shields.io/badge/macOS-000000?logo=apple&logoColor=white)
![Windows](https://img.shields.io/badge/Windows-0078D4?logo=windows&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-FCC624?logo=linux&logoColor=black)
![Android](https://img.shields.io/badge/Android-3DDC84?logo=android&logoColor=white)
![iOS](https://img.shields.io/badge/iOS-000000?logo=apple&logoColor=white)

**[Quick start](#quick-start)** &nbsp;·&nbsp;
**[Plugins](docs/plugins.md)** &nbsp;·&nbsp;
**[Remote desktop](docs/remote-desktop.md)** &nbsp;·&nbsp;
**[Mobile](docs/mobile.md)** &nbsp;·&nbsp;
**[简体中文](README.zh-CN.md)**

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/topology-dark.png">
  <img src="docs/readme/topology-light.png" width="960" alt="Portrait topology: four machines connected directly over an encrypted mesh, with port-forward and internet-exit connections">
</picture>

</div>

<br>

## What Portrait is

Portrait turns the machines you already own into one private network. It is a
decentralized mesh: nodes authenticate each other, find direct paths through
NAT when they can, and fall back to encrypted relays when they cannot. The mesh
state is replicated by the nodes themselves, so there is no management server
to keep running and no third party in the data path.

On top of that network, Portrait gives you a workspace that reaches every
member: tiled terminals, file browsing and editing, remote desktops, port
forwarding, internet exits, and plugins that run on the nodes rather than in a
single browser tab.

## Why it feels different

- **Direct by default, relayed when needed.** UDP (QUIC) and TCP share a port
  and use mutual TLS 1.3. QUIC supports NAT traversal and live path upgrades.
- **A workspace, not a tab.** Open a shell on the build server, browse files on
  the studio machine, preview a document from the NAS, and switch between them
  from one desk.
- **Network-native plugins.** A plugin is deployed by signed intent, cached by
  every member, and executed by the nodes that support it. Offline and
  unsupported machines still keep the package and its page.
- **No central coordinator.** Any node can relay traffic, hold a package, or act
  as the entry point for management. State converges through the existing
  topology protocol.
- **One binary, several faces.** Desktop app, tray panel, macOS notch, browser
  WebUI, terminal UI, and CLI all talk to the same local node.

## Quick start

**1 · Build Portrait.**

```sh
git clone https://github.com/ChaoMixian/portrait.git
cd portrait
task dev          # Vite + local node + desktop shell
```

For a production build:

```sh
task build        # binary at bin/portrait
```

You need Go 1.27.4+ and pnpm. Bun 1.4.5 is optional and only needed for
backend plugins; the release bundles carry it already.

**2 · Create a network.**

```sh
portrait up
```

Portrait prints a join command and starts the WebUI at
`http://127.0.0.1:17070`. The desktop app starts or attaches to the same node:

```sh
portrait app
```

**3 · Join the other machines.**

```sh
portrait join <token>
```

**4 · Use the mesh.**

```sh
portrait tui                  # machines, paths and an inline shell
portrait ssh studio-display   # open a shell by name, ID prefix or mesh IP
portrait ls --json            # machine-readable topology
```

## A workspace for the whole mesh

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/workspace-dark.png">
  <img src="docs/readme/workspace-dark.png" width="960" alt="Portrait Workspace: a terminal on one machine tiled beside a file manager on another">
</picture>

Every device sits on the same desk. Terminals, files, editors, previews and
remote desktops are real windows you can move, tile, snap, minimize, and pop
out into native windows. Broadcast mode sends one keystroke stream to several
terminals at once, and the launcher reaches apps and windows on any online
machine.

The browser UI, desktop shell, tray panel and terminal UI all use the same
authenticated local node, so a session can start in one surface and continue in
another.

## Plugins are network applications

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/monitor-dark.png">
  <img src="docs/readme/monitor-dark.png" width="960" alt="Portrait Performance monitor plugin reporting CPU, memory and uptime from four machines">
</picture>

Install, update, enable, disable and uninstall are network-wide operations.
Every node reconciles the same signed deployment intent; a supported node runs
the Bun executor, while an unsupported node keeps the package and the page and
reports `unsupported` instead of pretending to be live. Package digests pin the
exact code, and observations carry timestamps and freshness.

Plugin pages never enumerate peers or implement their own routing. They receive
resources, task IDs and invocations through the host SDK, inside a sandboxed
iframe with no host DOM, cookies or storage access.

The screenshot above is the built-in **Performance monitor**, a regular plugin
using only the public SDK. See [docs/plugins.md](docs/plugins.md) for the
protocol, lifecycle, security boundaries and test coverage.

## Reach any service, or the internet

| | |
| :-- | :-- |
| <img src="docs/readme/machines-light.png" width="520" alt="Machines page with direct paths, mesh addresses and one-click terminal/file actions"> | <img src="docs/readme/connections-dark.png" width="520" alt="Connections page with encrypted forward and proxy connections"> |
| **Machines** — mesh IPs, direct or relayed paths, RTT, NAT type and per-machine actions. | **Connections** — forward a local port to a service on another node, or exit internet traffic through it. |

Connections can be enabled per route, can relay through intermediate nodes, and
show the protocol and live traffic on both ends. A **forward** connection makes
a port on the listen node reach a service on the target node; a **proxy**
connection serves SOCKS5/HTTP on the listen node and exits from the target.

## Remote desktop

Remote desktop is browser-native and runs over the mesh. It needs no native
client and no inbound port on the target machine.

- Live video with hardware encoding: ScreenCaptureKit + VideoToolbox on macOS,
  DXGI + NVENC/AMF/oneVPL on Windows, X11 or PipeWire + NVENC/VA-API on Linux.
- H.264, HEVC or AV1 chosen from what the browser can decode; no still-image
  fallback.
- Multiple displays, absolute pointer movement, drags, wheel, full HID keyboard
  events, modifiers and gamepads.
- Desktop audio, UTF-8 clipboard sharing in both directions, keyframe recovery
  and automatic reconnect.

macOS needs **Screen Recording** for capture and **Accessibility** for input.
Linux Wayland asks the desktop portal for screen sharing. See
[docs/remote-desktop.md](docs/remote-desktop.md) for the wire format, platform
matrix and the macOS fusion-window behavior.

## Architecture

```mermaid
flowchart LR
  Laptop["Laptop<br/>Portrait node"] <-->|"UDP / TCP · TLS 1.3"| Home["Home server<br/>Portrait node"]
  Home <-->|"encrypted relay"| Edge["VPS<br/>Portrait node"]
  Laptop -. "direct path when NAT allows" .-> Edge
  Home --> Plugin["Plugin executor<br/>Bun"]
  Laptop --> Workspace["Workspace<br/>terminal · files · screen"]
```

A node owns its identity, mesh address, listeners and local services. Peer
sessions are authenticated with mutual TLS 1.3 bound to the network key and node
identity. Encrypted probes let a live QUIC session move between direct and
relayed UDP. Nodes rank relays by reachability and RTT across both hops and
keep the current path through small fluctuations. If either hop fails, they
try a backup relay. Bidirectional probes restore the direct path. An explicit
application relay going offline requires the route to reconnect.
During loss, a stall or a new high-latency relay handoff, a QUIC congestion
window below 32 KiB permits two extra copies of an encrypted packet. Copies
share a 192 KiB/s sender budget with a 32 KiB burst across all destinations.
QUIC discards duplicates at the receiver.

Both protocols listen on the same mesh port (17071 by default). Seeds use
`host:port`. Automatic mode gives QUIC a 250 ms head start before trying TCP
in parallel. TCP uses mutual TLS and Yamux multiplexing and can bootstrap
independently when UDP is blocked. Heartbeats, RTT, QUIC loss and TCP retransmits
(where available) guide carrier selection. When bulk transfers delay
interactive requests, the sender temporarily paces large writes. With a backlog
and sustained retransmission, peers can open up to four extra mutually
authenticated TCP connections on the mesh port and release them when idle.

When both peers negotiate transport v2, streams following node preferences can
move between TCP and UDP. The opener initiates a handoff on path or preference
changes. Peers match the stream ID and exchange consumed and buffered positions
to fill gaps in order. Applications can pause briefly during handoff and their
existing deadlines still apply. The in-memory resume window lasts up to 15
seconds after the physical stream disconnects. A process restart, network
switch or expired window requires reconnection. Older peers use the previous
protocol. Pinned streams stay on the chosen carrier.

Select a machine on the topology to set **Preferred mesh protocol** or
**Protocol preferences by peer**. Peer preferences override the node's
outbound default. Both allow fallback. When creating or editing a forward or
proxy, choose **Use node settings** to follow each hop's preference or pin
every hop to TCP or UDP. Pins require support on every node along the route.
These settings replicate with the topology and persist across restarts.

Durable desired state (nodes, connections, plugin deployments) is stored in the
topology CRDT. Observed state (paths, latency, plugin health, samples) is
timestamped and never silently promoted to desired state. Network changes fence
old executors and discard observations from the previous network.

## Security boundaries

| Layer | Boundary |
| :-- | :-- |
| **Mesh** | Mutual TLS 1.3 with certificates derived from the network key; node IDs are checked after the handshake. UDP packet relays forward encrypted QUIC packets. Explicit multi-hop forwards authenticate each hop. |
| **Local API** | The node listens on an owner-only Unix socket. The desktop shell exposes it through a random loopback bridge protected by a one-time bootstrap token and an HttpOnly SameSite cookie. |
| **TUN** | The main app stays unprivileged. A small platform helper creates and owns the TUN device; the app can run without it and still use the mesh. |
| **Plugins** | Backend plugins are trusted code and run with the node account's permissions. Plugin pages are sandboxed iframes without host DOM, cookies, fetch or storage access. |

## Repository map

| Path | What lives there |
| :-- | :-- |
| `cmd/portrait` | CLI, TUI, desktop composition root, `join`/`up`/`app` entry points |
| `internal/transport` | TCP and QUIC sessions, encrypted discovery, NAT traversal, relays |
| `internal/topology` | CRDT state, nodes, connections, plugin deployments |
| `internal/webui` | Authenticated HTTP/WebSocket API and embedded WebUI |
| `internal/desktop` | Wails shell, tray, notch, bridge, native windows |
| `internal/plugin` | Package format, Bun supervision, resources and task protocol |
| `plugins/monitor` | Built-in plugin using only the public SDK |
| `web` | React WebUI, workspace, topology canvas and plugin host |
| `packages/plugin-ui` | Public plugin page SDK and i18n helper |
| `docs` | Protocol and platform documentation |

## Development

```sh
task dev          # full stack with hot reload
task check        # lint, typecheck and tests
task build        # WebUI + icons + single desktop binary
task package      # platform package from that binary
```

The WebUI can be developed against a running node:

```sh
task dev:backend  # node only
task dev:web      # Vite on 127.0.0.1:5173
```

### Regenerate the README screenshots

The images in this README are generated, not hand-captured:

```sh
cd .github/readme-screenshots
npm install
npx playwright install chromium   # or: PLAYWRIGHT_CHANNEL=chrome npm run capture
npm run capture
```

`capture.mjs` builds the current WebUI and binary, starts a throwaway four-node
mesh with a fake home directory, seeds topology and connections, installs the
monitor plugin, logs in to the real WebUI, and writes the dark/light screenshots
into `docs/readme/`. It never touches your real nodes, files or plugin
deployments. Set `PORTRAIT_SHOTS_KEEP=1` to keep the temporary node data and
logs.

## Status

Portrait is at **v0.2.0** and moving quickly. The desktop app is the primary
target; Android and iOS are experimental and need real-device validation for
VPN, background and capture paths. A cross-compile is not a substitute for
platform runtime validation.

Documentation: [plugins](docs/plugins.md) · [remote desktop](docs/remote-desktop.md) · [mobile](docs/mobile.md)
