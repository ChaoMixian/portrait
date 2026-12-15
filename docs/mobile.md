# Android / iOS 实验性支持

本项目使用 **Wails v3.1.0**（2026-12-15 通过 Go module proxy 查询的最新发布版）与相同版本的 @wailsio/runtime。移动端宿主取自锁定版本的 Wails module cache，不从 main 分支下载模板。上游说明：[Android](https://github.com/wailsapp/wails/blob/v3.1.0/ANDROID.md)、[iOS](https://github.com/wailsapp/wails/blob/v3.1.0/IOS.md)。

## 功能与边界

| 功能 | Android | iOS |
| --- | --- | --- |
| 创建/加入网络、拓扑、节点和转发配置 | 支持 | 支持 |
| Mesh IPv4 TUN（TCP、UDP、ICMP） | VpnService + gVisor | PacketTunnelProvider + gVisor |
| 后台运行 | 带断开操作的前台服务通知 | 独立 Network Extension 进程 |
| 访问远端终端、文件、屏幕 | 复用现有客户端 | 复用现有客户端 |
| 文件上传、编辑、预览 | WebView 文件选择器 / API | WKWebView 文件选择器 / API |
| 文件导出 | 系统分享面板 / FileProvider | 系统分享面板，可存储到“文件” |
| 本机 shell、屏幕采集、桌面控制服务 | 不提供 | 不提供 |
| 桌面提权 helper、托盘、桌面自启动 | 不适用 | 不适用 |

TUN 只安装当前 Mesh CIDR 路由，**不接管默认路由或 DNS**。Android 将 Portrait 自身排除出 VPN，避免组网传输回流；应用内访问远端使用 mesh overlay。iOS 使用公开 NEPacketTunnelFlow 包 API，不读取私有 utun FD。移动端系统通常一次只允许一个个人 VPN；与其他 VPN 同时使用的行为由系统决定。

远程桌面解码能力取决于设备 WebCodecs 支持。文件导出单文件上限 256 MiB，暂存副本在下一次导出时清理超过 24 小时的文件。移动端默认不暴露本机文件系统和终端。iOS 核心随 VPN 扩展运行，首次使用需要允许系统 VPN 配置。

## 架构

- cmd/portrait-mobile：Wails 移动 UI；cmd/portrait-vpn：iOS 扩展的 Go archive。
- internal/mobile：核心启动/停止、原生 TUN 配置交接、包队列，以及带每次启动随机令牌的 loopback API。
- internal/mobileffi：Android JNI、iOS C ABI；负责 FD/包队列所有权交接。
- internal/meshtun/external*.go：系统管理的 TUN 包通道和 gVisor 链路端点。所有移动构建必须带 with_gvisor。
- build/android、build/ios：各系统的构建资源和项目生成器；build/build-android.sh、build/build-ios.sh 为构建入口。
- internal/mobile/android、internal/mobile/ios：原生运行时代码；生成器将其复制到平台工程中编译。

移动服务以 EmbeddedUI 模式启动核心，不额外开放桌面 WebUI 或 Unix socket。Wails 从进程内资源服务加载页面。API 和 WebSocket 通过随机端口的 127.0.0.1 网关访问，必须提供随机令牌，并检查来源。连接描述文件写入应用私有目录，权限为 0600；iOS 通过仅本应用和扩展可访问的 App Group 共享。停止服务时移除描述文件、关闭所有连接及 TUN，UI 会等待重连。

Android 原生 FD 通过 detachFd() 转移给 Go，由 Go 关闭；撤销 VPN 会停止服务。iOS 的有界包队列在关闭时解除读写阻塞。变更 Mesh CIDR 会关闭旧 TUN 并重新应用原生路由。锁屏后的 iOS 数据访问使用 NSFileProtectionCompleteUntilFirstUserAuthentication。

## 构建

通用要求：项目所需 Go 版本、pnpm，以及可选的 go-task。首次构建先安装和生成 WebUI：

    pnpm --dir web install --frozen-lockfile
    pnpm --dir web build

Android：JDK 21、Android SDK 36、NDK 29.0.14206865。可通过 ANDROID_HOME / ANDROID_SDK_ROOT、ANDROID_NDK_HOME 指定路径。

    task build:android
    # 没有 go-task 时：
    sh build/build-android.sh
    # x86_64 模拟器：
    ARCH=amd64 sh build/build-android.sh

产物：dist/Portrait-VERSION-android-ARCH-debug.apk。原始 Gradle 产物位于 build/android/generated/project/app/build/outputs/apk/debug/app-debug.apk。Android Studio 打开 build/android/generated/project。每次运行脚本会重建宿主模板，构建配置的持久修改应写在 build/android，原生服务代码修改应写在 internal/mobile/android。

若 Maven Central 在本地网络返回 403，可显式配置 HTTPS Maven 镜像，例如：

    PORTRAIT_MAVEN_MIRROR=https://maven.aliyun.com/repository/central sh build/build-android.sh

发布构建使用 GRADLE_TASK=assembleRelease 或 bundleRelease，并设置 Wails 模板支持的 ANDROID_KEYSTORE_FILE、ANDROID_KEYSTORE_PASSWORD、ANDROID_KEY_ALIAS、ANDROID_KEY_PASSWORD。默认调试签名产物不能直接作为商店发布包。

Android 的间接依赖 anet v0.0.5 仍引用 Go 私有 zone cache。build/android/compat.go 生成仅 Android 构建使用的本地副本和 modfile，删除可选的私有缓存写入，保留接口枚举；不修改 module cache、不关闭 Go 链接检查。Android IPv6 link-local 地址应使用数字 scope；本项目 TUN 本身仅承载 IPv4 Mesh。

iOS：macOS、完整 Xcode、iOS SDK。生成的工程包含 App 与嵌入的 Packet Tunnel Extension 两个 target。

    task build:ios
    # 没有 go-task 时：
    sh build/build-ios.sh
    # 只生成可用 Xcode 打开的工程：
    go run ./build/ios
    open build/ios/generated/project/Portrait.xcodeproj

模拟器产物：dist/bundle/ios-iphonesimulator-arm64/Portrait.app。Xcode 中间产物位于 build/ios/generated/DerivedData。模拟器可验证 UI 与构建，**VPN 数据通道需要真机验证**。

真机开发构建：

    DEVELOPMENT_TEAM=YOUR_TEAM_ID IOS_SDK=iphoneos sh build/build-ios.sh

在 Apple Developer 账户为主应用和扩展启用 Network Extensions / Packet Tunnel 和相同 App Group，并配置对应 provisioning profile。默认标识为 io.portrait.mesh、io.portrait.mesh.vpn 和 group.io.portrait.mesh；用 PORTRAIT_APP_ID、PORTRAIT_APP_GROUP 定制。工程使用自动签名，账户和证书需在 Xcode 配置。Archive/商店发布还需正式签名、版本号和分发配置。

## 项目约定

平台构建输入按系统放在 build/android、build/ios；生成工程和兼容依赖放在各自的 generated 目录中并忽略提交。分发产物放在 dist。版本号、构建号、提交号和时间复用 build/build-info.sh 与 PORTRAIT_VERSION、PORTRAIT_SHORT_VERSION、PORTRAIT_BUILD、PORTRAIT_COMMIT、PORTRAIT_BUILD_TIME，Go 核心和原生包元数据使用同一来源。

桌面端保持单二进制的 CLI/TUI/WebUI/GUI。Android 需要 Wails JNI 动态库，iOS 需要应用及独立 VPN 扩展，因此移动端入口是该桌面约定的系统限制例外。共享代码仍使用 internal/mobile；mobile 在这里表示复用层，不是系统名称。

Gradle/Xcode 工程生成器和 Android 兼容处理均由 Go 实现，仅使用标准库，共享代码位于 build/internal/buildutil。无需额外脚本解释器。原生运行时代码仍放在 internal 下。

## 验证

    task check
    # 或分别执行：
    pnpm --dir web typecheck
    go test -tags purego ./...
    go test -race -tags purego,with_gvisor ./internal/mobile ./internal/meshtun ./internal/app ./internal/webui
    go vet -unsafeptr=false -tags purego ./...

构建生成器测试覆盖：重复生成保持稳定、版本及 App Group 写入、iOS 扩展依赖和嵌入、上游模板变更检测，以及不修改 module cache 的 Android 兼容处理。

运行时测试覆盖：网关拒绝无令牌和非允许来源、私有连接文件权限、关闭 WebSocket、包边界和关闭解阻塞、原生配置取消/拒绝后清理、核心启动/停止、外部 TUN 的创建关闭，以及经过 gVisor 端点和 mesh pinger 的 ICMP 收发。

真机验收仍需覆盖：首次允许/拒绝/再次授权、加入同一网络、双向 TCP/UDP/ICMP、TUN 切换与 Mesh CIDR 变化、锁屏与前后台切换、Wi-Fi/蜂窝切换、系统撤销 VPN、远端文件导出和屏幕解码。签名成功或模拟器构建成功不代表这些场景已通过。
