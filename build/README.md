# build

Build-time entry points, platform resources and generated development state
live here. Application code stays under `cmd/`, `internal/`, `web/` and
`brand/`.

Install [go-task](https://taskfile.dev/) once:

```sh
go install github.com/go-task/task/v3/cmd/task@latest
```

Packaging tools (`mkdmg`, `nfpm`, `go-winres`) are pinned in
`build/tools/go.mod` and installed into `build/.tools/` by `task tools`.
They are not committed to the repository.

## One binary, four surfaces

Every desktop Portrait binary contains all four surfaces:

- CLI
- TUI
- WebUI
- Wails GUI

On desktop, there is no separate headless or desktop binary. A bundle or installer only
changes the files around the same binary.

| Path | Purpose |
| --- | --- |
| `dev.sh` | Full development stack: Vite, node and desktop shell |
| `build-portrait.sh` | Build the full binary for one OS/architecture |
| `bundle-portrait.sh` | Assemble a platform bundle from the full binary |
| `package-portrait.sh` | Build DMG, zip, MSI, deb and rpm packages |
| `package-macos-app.sh` | Assemble the macOS `.app` bundle |
| `build-android.sh` | Build the Android Wails app and VPN service; copy APK/AAB to `dist/` |
| `build-ios.sh` | Build the iOS app and VPN extension; copy the app to `dist/bundle/` |
| `build-ios-archive.sh` | Compile a Go archive for an Xcode target |
| `build-info.sh` | Shared version, build, commit and timestamp defaults |
| `android/` | Android manifest, project generator and compatibility tooling |
| `ios/` | iOS project and metadata generators |
| `android/generated/`, `ios/generated/` | Ignored native projects, dependencies and intermediate artifacts |
| `version.sh` | Read the user-facing version from `internal/buildinfo/version.go` |
| `icon/main.go` | Generate brand, platform and macOS AppIcon assets |
| `darwin/Info.plist.in` | macOS bundle metadata template |
| `darwin/AppIcon.icon/` | Icon Composer document (layers and light/dark/tinted fills) |
| `darwin/Assets.car` | Compiled macOS AppIcon, committed for packaging |
| `darwin/Portrait.icns` | macOS fallback icon, committed for older systems |
| `windows/winres.json` | Windows icon, manifest and version resources |
| `windows/nfpm.yaml.in` | Windows MSI package metadata |
| `linux/portrait.desktop` | Linux desktop entry |
| `linux/nfpm.yaml.in` | Linux deb/rpm package metadata |
| `.dev/` | Ignored binaries, PID state and logs from `dev.sh` |
| `.tools/` | Ignored locally cached packaging tools |

macOS DMGs use `github.com/leaanthony/dmg`: `BackendAuto` chooses
`hdiutil` on macOS and the pure-Go HFS+/UDIF backend elsewhere. The DMG
includes the `/Applications` drop link and can be built on another OS when
the app bundle already exists.

`task icons` regenerates the brand, Windows and Linux PNGs plus the macOS
AppIcon source layers on every platform. Run `task icons:macos` on macOS with
Xcode tools when the icon changes; it rebuilds `Portrait.icns` and `Assets.car`
for commit. Normal builds use the committed macOS assets, so packaging works on
hosts without Xcode and does not rewrite them.

The experimental Android and iOS builds are exceptions to the desktop
single-binary layout: Wails uses a JNI shared library on Android, while iOS
requires a separate Packet Tunnel extension. Their runtime sources stay under
`cmd/` and `internal/mobile/{android,ios}/`; the project generators copy them
into the native build. Shared Go code stays under `internal/mobile`.
The generators use Go and its standard library, alongside the Android/Xcode
toolchains. See [mobile build and signing details](../docs/mobile.md).

Platform resources are added only when their packager uses them; empty
platform directories are not placeholders.

## Development handover

`./build/dev.sh` runs two Portrait processes from the same binary:

- the **shell** (`portrait app --attach`) owns the window, tray and loopback
  bridge;
- the **node** (`portrait up`) owns the store, transport, overlay, TUN and
  WebUI.

The shell's bridge listens on a stable port and proxies `/api`, `/ws` and
`/_desktop` to the node's Unix socket. When a Go file changes, the script
builds a new binary and restarts only the node. The shell, its desktop
session cookie and the Vite page stay alive; the WebSocket reconnects and
receives a fresh snapshot.

If the build fails, the old binary keeps serving. If the new binary builds
but the node cannot start, the script falls back to the previous binary.

UI files under `web/src` are served by Vite, so saves hot-reload without a
Go rebuild. Use the Vite URL (`http://127.0.0.1:5173`) for development; the
node's `17080` WebUI serves whatever was last embedded in `web/dist`.

## Commands

```sh
task dev                 # Vite + node + desktop shell
task dev:backend         # node only
task dev:web             # Vite only, proxied to the node's WebUI

task tools               # install pinned packaging tools
task build               # full binary for this platform
task build:all           # full binaries for every supported desktop platform
task build:android       # experimental Android APK (NDK + JDK + SDK)
task build:ios           # experimental iOS simulator app (Xcode)
task build:ios:device    # signed iOS device app (DEVELOPMENT_TEAM required)
task prepare:android    # generate Android Studio project
task prepare:ios        # generate Xcode project
task test:mobile        # native VPN and gateway tests with race detection
task icons               # regenerate brand/platform icons and AppIcon layers
task icons:macos         # rebuild committed Portrait.icns and Assets.car

task bundle              # current-platform bundle
task bundle:all          # bundles for every supported platform

task package             # current-platform package
task package:all         # packages for every supported platform

task release             # current-platform release
task release:all         # every supported platform

task test                # Go tests
task test:race           # Go tests with the race detector
task lint                # gofmt + go vet + TypeScript
task check               # lint + test
task clean
```

Current artifact matrix:

| Platform | Binaries | Packages |
| --- | --- | --- |
| macOS amd64/arm64 | full binary | `.app`, `.dmg` |
| Windows amd64/arm64 | full `.exe` with icon/version/manifest | zip, MSI |
| Linux amd64/arm64 | full binary | tar.gz, deb, rpm |
| Android arm64/amd64 (experimental) | Wails shared library + VPN service | APK/AAB |
| iOS arm64 (experimental) | app + Packet Tunnel extension | simulator/device .app |

The GUI needs the target platform's WebView runtime when GUI mode starts.
The CLI, TUI and WebUI modes do not.

## Environment

Development variables:

| Variable | Default |
| --- | --- |
| `PORTRAIT_DEV_DATA_DIR` | `.dev-data` |
| `PORTRAIT_DEV_UI_ADDR` | `127.0.0.1:17080` |
| `PORTRAIT_DEV_MESH_ADDR` | `127.0.0.1:17081` |
| `PORTRAIT_DEV_BRIDGE_ADDR` | `127.0.0.1:17082` |
| `PORTRAIT_DEV_WEB_PORT` | `5173` |
| `PORTRAIT_DEV_UI_PASSWORD` | `portrait` |
| `PORTRAIT_DEV_TUN` | `0` |

Packaging variables:

| Variable | Purpose |
| --- | --- |
| `PORTRAIT_VERSION` | User-facing version stamped into the binary and artifact names |
| `PORTRAIT_SHORT_VERSION` | Platform metadata/package version |
| `PORTRAIT_BUILD` | Build number stamped into the binary and macOS `CFBundleVersion` |
| `PORTRAIT_COMMIT` | Short commit hash (with `-dirty` for modified trees) stamped into the binary |
| `PORTRAIT_BUILD_TIME` | RFC3339 build timestamp stamped into the binary |
| `PORTRAIT_BUNDLE_ID` | macOS bundle identifier |
| `PORTRAIT_MIN_MACOS` | Minimum macOS version |
| `PORTRAIT_CODESIGN_IDENTITY` | Explicit macOS signing identity |

The dev ports differ from the normal `17070/17071` so a running Portrait
does not collide with the development node. TUN is off by default for the
same reason; set `PORTRAIT_DEV_TUN=1` when the change needs a real interface.
The mesh listener is loopback-only too; override `PORTRAIT_DEV_MESH_ADDR`
with a LAN address when testing between machines.

To restart the window and tray without touching the node:

```sh
touch build/.dev/restart-shell
```

The script also restarts the shell automatically when code under
`cmd/portrait`, `internal/desktop`, `internal/i18n` or `brand/` changes.

## Plugin runtime

Desktop bundles include the official compressed Bun 1.4.5 archive, checksum and
upstream notices. Python 3 is required for bundling; verified archives are
cached under build/.tools/bun. The archive is in runtime/ beside the binary
(macOS: Contents/Resources/runtime; Linux packages:
/usr/lib/portrait/runtime). On the first backend-plugin start, Portrait verifies
the archive checksum and extracts it under the node data directory. A bare
binary keeps working without Bun, but backend plugins report unavailable.
Development explicitly uses PORTRAIT_BUN or the Bun executable on PATH. See
[plugin architecture](../docs/plugins.md).
