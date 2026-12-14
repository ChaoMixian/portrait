# build

Build-time entry points and generated development state live here. The
application code stays under `cmd/`, `internal/`, `web/` and `brand/`.

| Path | Purpose |
| --- | --- |
| `dev.sh` | Full development stack: Vite, node and desktop shell |
| `package-macos-app.sh` | Package `dist/Portrait.app` |
| `.dev/` | Ignored binaries, PID state and logs from `dev.sh` |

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
make dev                 # Vite + node + desktop shell
make dev-backend         # node only
make dev-web             # Vite only, proxied to the node's WebUI
make macos-app           # package the macOS app
```

Useful environment variables:

| Variable | Default |
| --- | --- |
| `PORTRAIT_DEV_DATA_DIR` | `.dev-data` |
| `PORTRAIT_DEV_UI_ADDR` | `127.0.0.1:17080` |
| `PORTRAIT_DEV_MESH_ADDR` | `127.0.0.1:17081` |
| `PORTRAIT_DEV_BRIDGE_ADDR` | `127.0.0.1:17082` |
| `PORTRAIT_DEV_WEB_PORT` | `5173` |
| `PORTRAIT_DEV_UI_PASSWORD` | `portrait` |
| `PORTRAIT_DEV_TUN` | `0` |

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
