<div align="center">

<a href="https://github.com/ChaoMixian/portrait"><img src="brand/icon-512.png" width="112" alt="Portrait"></a>

# Portrait

### 你自己的私有网络。

**终端、文件、远程桌面和网络原生插件，都在一个 Mesh 里。**<br>
在一台机器上创建网络，其他机器运行一条加入命令，每台设备都会获得私有 Mesh IP。
没有中心协调器，没有 VPN 账号，也不需要端口转发。

[![Version](https://img.shields.io/github/v/tag/ChaoMixian/portrait?label=version&color=111111)](https://github.com/ChaoMixian/portrait/releases)
[![Stars](https://img.shields.io/github/stars/ChaoMixian/portrait?style=flat&color=111111)](https://github.com/ChaoMixian/portrait/stargazers)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)

![macOS](https://img.shields.io/badge/macOS-000000?logo=apple&logoColor=white)
![Windows](https://img.shields.io/badge/Windows-0078D4?logo=windows&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-FCC624?logo=linux&logoColor=black)
![Android](https://img.shields.io/badge/Android-3DDC84?logo=android&logoColor=white)
![iOS](https://img.shields.io/badge/iOS-000000?logo=apple&logoColor=white)

**[快速开始](#快速开始)** &nbsp;·&nbsp;
**[插件](docs/plugins.md)** &nbsp;·&nbsp;
**[远程桌面](docs/remote-desktop.md)** &nbsp;·&nbsp;
**[移动端](docs/mobile.md)** &nbsp;·&nbsp;
**[English](README.md)**

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/zh/topology-dark.png">
  <img src="docs/readme/zh/topology-light.png" width="960" alt="Portrait 拓扑：四台机器通过加密 Mesh 直连，并带有端口转发和互联网出口连接">
</picture>

</div>

<br>

## Portrait 是什么

Portrait 把你已有的机器变成一张私有网络。它是一个去中心化 Mesh：节点互相
认证，能直连时走直连，不能直连时通过加密中继。Mesh 状态由节点自己复制，没有
需要常驻的管理服务器，也没有第三方位于数据路径上。

在这张网络之上，Portrait 提供一个覆盖所有成员的工作台：平铺终端、文件浏览和
编辑、远程桌面、端口转发、互联网出口，以及运行在节点上而不是某个网页标签里的
插件。

## 为什么不一样

- **默认直连，必要时中继。** UDP（QUIC）与 TCP 共用端口，使用双向 TLS 1.3 认证。
  支持自动 NAT 穿透，QUIC 会话可以在直连和中继路径之间切换。
- **是工作台，不是网页标签。** 在构建服务器上开终端，在工作室机器上浏览文件，
  在 NAS 上预览文档，然后从同一个桌面切换。
- **插件是网络应用。** 插件通过签名后的部署意图同步，每个节点缓存包，支持的
  节点负责执行；离线或不支持的平台仍然保留包和页面。
- **没有中心协调器。** 任何节点都可以做中继、保存安装包，或作为管理入口。状态
  通过现有拓扑协议收敛。
- **一个二进制，多种入口。** 桌面应用、托盘、macOS 刘海、浏览器 WebUI、终端
  TUI 和 CLI 都连接同一个本地节点。

## 快速开始

**1 · 构建 Portrait。**

```sh
git clone https://github.com/ChaoMixian/portrait.git
cd portrait
task dev          # Vite + 本地节点 + 桌面壳
```

生产构建：

```sh
task build        # 产物在 bin/portrait
```

需要 Go 1.27.4+ 和 pnpm。Bun 1.4.5 是可选的，只有后端插件需要；正式发布包会
自带它。

**2 · 创建网络。**

```sh
portrait up
```

Portrait 会打印加入命令，并在 `http://127.0.0.1:17070` 启动 WebUI。桌面应用会
启动或附着到同一个节点：

```sh
portrait app
```

**3 · 让其他机器加入。**

```sh
portrait join <token>
```

**4 · 开始使用。**

```sh
portrait tui                  # 机器、路径和内嵌终端
portrait ssh studio-display   # 按名字、ID 前缀或 Mesh IP 开终端
portrait ls --json            # 机器可读的拓扑
```

## 整个 Mesh 的工作台

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/zh/workspace-dark.png">
  <img src="docs/readme/zh/workspace-dark.png" width="960" alt="Portrait 工作台：一台机器的终端和另一台机器的文件管理器并排平铺">
</picture>

每台设备都在这张桌面上。终端、文件、编辑器、预览和远程桌面都是真实窗口，可以
移动、平铺、吸附、最小化，也可以弹出为独立原生窗口。广播模式可以把一次按键
同时发到多个终端，启动台可以直接访问任意在线机器上的应用和窗口。

浏览器 UI、桌面壳、托盘面板和终端 UI 都使用同一个经过认证的本地节点，所以一个
会话可以从一个入口开始，在另一个入口继续。

## 插件就是网络应用

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/zh/monitor-dark.png">
  <img src="docs/readme/zh/monitor-dark.png" width="960" alt="Portrait 性能监控插件，显示四台机器的 CPU、内存和运行时间">
</picture>

安装、更新、启用、停用和卸载都是全网操作。每个节点根据同一份签名部署意图独立
收敛；支持的节点启动 Bun 执行器，不支持的节点保留包和页面，并报告
`unsupported`，而不是假装在线。包摘要锁定确切代码，观测数据带有时间戳和新鲜度。

插件页面不枚举 peer，也不实现自己的 Mesh 路由。它们通过宿主 SDK 获取资源、任务
ID 和调用入口，运行在没有宿主 DOM、Cookie 或存储访问权限的沙箱 iframe 中。

上图中的 **性能监控** 是内置插件，只使用公开 SDK。协议、生命周期、安全边界和
测试覆盖见 [docs/plugins.md](docs/plugins.md)。

## 从任何节点访问服务或互联网

| | |
| :-- | :-- |
| <img src="docs/readme/zh/machines-light.png" width="520" alt="设备页：直连路径、Mesh 地址，以及一键打开终端和文件"> | <img src="docs/readme/zh/connections-dark.png" width="520" alt="连接页：加密的转发和代理连接"> |
| **设备** — Mesh IP、直连或中继路径、RTT、NAT 类型和每台机器的操作。 | **连接** — 把本地端口转发到另一台节点的服务，或让流量从该节点访问互联网。 |

连接可以单独启用，可以经过中间节点中转，并显示两端的协议和实时流量。
**转发**连接让监听节点上的端口到达目标节点上的服务；**代理**连接在监听节点上
提供 SOCKS5/HTTP，流量从目标节点出去。

## 远程桌面

远程桌面是浏览器原生的，直接跑在 Mesh 上；目标机器不需要安装原生客户端，也不
需要开放入站端口。

- 硬件编码的实时画面：macOS 使用 ScreenCaptureKit + VideoToolbox，Windows 使用
  DXGI + NVENC/AMF/oneVPL，Linux 使用 X11 或 PipeWire + NVENC/VA-API。
- 根据浏览器解码能力选择 H.264、HEVC 或 AV1，不退回静态图。
- 多显示器、绝对指针、拖拽、滚轮、完整 HID 键盘事件、修饰键和手柄。
- 桌面音频、双向 UTF-8 剪贴板、关键帧恢复和自动重连。

macOS 采集需要 **屏幕录制** 权限，输入需要 **辅助功能** 权限。Linux Wayland
会通过桌面 portal 请求共享。线路格式、平台矩阵和 macOS 单窗口 fusion 行为见
[docs/remote-desktop.md](docs/remote-desktop.md)。

## 架构

```mermaid
flowchart LR
  Laptop["笔记本<br/>Portrait 节点"] <-->|"UDP / TCP · TLS 1.3"| Home["家庭服务器<br/>Portrait 节点"]
  Home <-->|"加密中继"| Edge["VPS<br/>Portrait 节点"]
  Laptop -. "NAT 允许时走直连" .-> Edge
  Home --> Plugin["插件执行器<br/>Bun"]
  Laptop --> Workspace["工作台<br/>终端 · 文件 · 屏幕"]
```

节点拥有自己的身份、Mesh 地址、监听器和本地服务。Peer 会话使用双向 TLS 1.3
认证，证书绑定网络密钥和节点身份。路径发现使用加密探测；同一条 QUIC 会话可以
在直连和加密中继之间切换。节点按两段路径的可达性和往返时间选择中继，
小幅波动时保留当前路径。中继离线或后半段失联时，节点会尝试备用中继，
直连经双向探测恢复后再切回。指定的应用层中转节点离线时，需要重新建立该路由。
中继路径丢包、停滞或刚切到高延迟中继时，若 QUIC 拥塞窗口小于 32 KiB，
发送端可为同一加密包补发两份副本。所有目标共享每秒 192 KiB 的副本额度，
突发上限 32 KiB。接收端由 QUIC 去重。

Mesh 默认在同一个端口（17071）监听 UDP 和 TCP。种子地址仍使用 `主机:端口`。
自动模式优先尝试 QUIC，250 毫秒后仍未建连就并行尝试 TCP。TCP 通过双向 TLS
认证和 Yamux 多路复用，可在 UDP 完全不可用时独立加入网络。节点结合心跳、往返时间、
QUIC 丢包以及系统支持的 TCP 重传统计选择协议。若大流量传输导致交互请求排队，
节点会临时调整大块写入的节奏。TCP 出现持续重传且数据积压时，每对节点按需增加
至多四条双向 TLS 连接，在同一组网端口并行传输并按序交付，空闲后释放。

两端都支持第 2 版传输协议时，跟随节点设置的长连接可在 TCP 和 UDP 之间迁移。
发起方根据链路质量或偏好变更发起切换，双方核对流 ID、已读和已缓冲的位置，
补齐缺失的数据。切换期间应用可能短暂停顿，原有读写超时继续生效。物理流断开后，
节点在内存中保留续传状态最多 15 秒。进程重启、切换网络或超过恢复时间后需要重连。
旧版节点使用原协议，显式固定协议的连接始终使用所选协议。

在拓扑中选中节点，设置「默认组网协议」或展开「按对端设置协议偏好」。对端偏好
覆盖该节点的出站默认值，两者都允许故障回退。创建或编辑转发、代理连接时，
「跟随节点设置」使用各跳的偏好，指定 TCP 或 UDP 则将每一跳固定为该协议。
使用固定协议时，路径上的节点都需要支持该功能。设置随拓扑同步并在重启后保留。

持久期望状态（节点、连接、插件部署）存放在拓扑 CRDT 中。观测状态（路径、延迟、
插件健康、采样）带时间戳，绝不会被悄悄提升为期望状态。网络切换会隔离旧执行器，
并丢弃旧网络的观测。

## 安全边界

| 层 | 边界 |
| :-- | :-- |
| **Mesh** | 双向 TLS 1.3，证书由网络密钥派生；握手完成后校验节点 ID。UDP 包中继只转发加密 QUIC 包。显式多跳转发使用逐跳认证的连接。 |
| **本地 API** | 节点只监听归当前用户所有的 Unix socket。桌面壳通过随机回环端口桥接，使用一次性 bootstrap token 和 HttpOnly SameSite Cookie 保护。 |
| **TUN** | 主程序保持非特权。小的平台 helper 负责创建和持有 TUN 设备；没有 helper 也能使用 Mesh。 |
| **插件** | 后端插件是受信任代码，以节点账号权限运行。插件页面是沙箱 iframe，不能访问宿主 DOM、Cookie、fetch 或 storage。 |

## 目录

| 路径 | 内容 |
| :-- | :-- |
| `cmd/portrait` | CLI、TUI、桌面组装根、`join`/`up`/`app` 入口 |
| `internal/transport` | TCP 和 QUIC 会话、加密发现、NAT 穿透、中继 |
| `internal/topology` | CRDT 状态、节点、连接、插件部署 |
| `internal/webui` | 认证后的 HTTP/WebSocket API 和内嵌 WebUI |
| `internal/desktop` | Wails 桌面壳、托盘、刘海、桥接、原生窗口 |
| `internal/plugin` | 包格式、Bun 监管、资源和任务协议 |
| `plugins/monitor` | 只使用公开 SDK 的内置插件 |
| `web` | React WebUI、工作台、拓扑画布和插件宿主 |
| `packages/plugin-ui` | 公开插件页面 SDK 和 i18n 辅助 |
| `docs` | 协议和平台文档 |

## 开发

```sh
task dev          # 完整开发栈，热更新
task check        # lint、类型检查和测试
task build        # WebUI + 图标 + 单桌面二进制
task package      # 从该二进制打平台包
```

只开发 WebUI：

```sh
task dev:backend  # 只启动节点
task dev:web      # Vite 运行在 127.0.0.1:5173
```

### 重新生成 README 截图

本 README 的图片是自动生成的，不是手动截图：

```sh
cd .github/readme-screenshots
npm install
npx playwright install chromium   # 或者：PLAYWRIGHT_CHANNEL=chrome npm run capture
npm run capture
```

`capture.mjs` 会构建当前 WebUI 和二进制，启动一个临时的四节点 Mesh，使用假 home
目录，填充拓扑和连接，安装性能监控插件，登录真实 WebUI，然后把深色/浅色截图写进
`docs/readme/`。它不会碰你的真实节点、文件或插件部署。设置
`PORTRAIT_SHOTS_KEEP=1` 可以保留临时节点数据和日志。

## 状态

Portrait 目前是 **v0.2.0**，仍在快速迭代。桌面端是主要目标；Android 和 iOS 仍是
实验性支持，VPN、后台和采集路径需要真机验证。交叉编译不能替代平台运行时验证。

文档：[插件](docs/plugins.md) · [远程桌面](docs/remote-desktop.md) · [移动端](docs/mobile.md)
