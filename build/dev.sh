#!/usr/bin/env bash
# Build and run Portrait's development stack.
#
# The desktop window and tray are one process (the "shell"); the node is
# another. Only the node is restarted when Go changes, so the window, tray,
# Vite connection and desktop session survive. Vite owns UI hot reload, and
# the shell's loopback bridge stays up while the node comes and goes.
#
# Usage:
#   ./build/dev.sh                 full stack: Vite + node + desktop shell
#   ./build/dev.sh --backend-only  node only, for working on the WebUI
set -euo pipefail

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

MODE=${1:-}
DEV_DIR="$ROOT/build/.dev"
# Development uses installed Bun when available; releases use the bundled runtime.
if [ -z "${PORTRAIT_BUN:-}" ] && command -v bun >/dev/null 2>&1; then
  export PORTRAIT_BUN="$(command -v bun)"
fi
BIN="$DEV_DIR/portrait"

DATA_DIR=${PORTRAIT_DEV_DATA_DIR:-.dev-data}
UI_ADDR=${PORTRAIT_DEV_UI_ADDR:-127.0.0.1:17080}
MESH_ADDR=${PORTRAIT_DEV_MESH_ADDR:-127.0.0.1:17081}
BRIDGE_ADDR=${PORTRAIT_DEV_BRIDGE_ADDR:-127.0.0.1:17082}
WEB_PORT=${PORTRAIT_DEV_WEB_PORT:-5173}
WEB_URL="http://127.0.0.1:$WEB_PORT"
BRIDGE_URL="http://$BRIDGE_ADDR"
UI_PASSWORD=${PORTRAIT_DEV_UI_PASSWORD:-portrait}
DEV_NAME=${PORTRAIT_DEV_NAME:-portrait-dev}
DEV_TUN=${PORTRAIT_DEV_TUN:-0}

backend_pid=""
web_pid=""
shell_pid=""

need() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "[dev] missing $1; install it first" >&2
    exit 1
  }
}

stop_pid() {
  local pid=$1
  local name=$2
  [ -n "$pid" ] || return 0
  if ! kill -0 "$pid" 2>/dev/null; then
    wait "$pid" 2>/dev/null || true
    return 0
  fi
  kill -TERM "$pid" 2>/dev/null || true
  local i=0
  while [ "$i" -lt 50 ] && kill -0 "$pid" 2>/dev/null; do
    sleep 0.1
    i=$((i + 1))
  done
  if kill -0 "$pid" 2>/dev/null; then
    kill -KILL "$pid" 2>/dev/null || true
  fi
  wait "$pid" 2>/dev/null || true
  echo "[dev] $name stopped"
}

cleanup() {
  trap - EXIT INT TERM
  stop_pid "$shell_pid" shell
  stop_pid "$backend_pid" backend
  stop_pid "$web_pid" web
}
trap cleanup EXIT INT TERM

fingerprint() {
  {
    find cmd internal web -type f -name '*.go' ! -name '*_test.go' -exec cksum {} + 2>/dev/null || true
    find plugins packages -type f ! -path "*/node_modules/*" -exec cksum {} + 2>/dev/null || true
    cksum go.mod go.sum 2>/dev/null || true
  } | sort | cksum | awk '{print $1}'
}

shell_fingerprint() {
  {
    find cmd/portrait internal/desktop internal/i18n -type f -name '*.go' ! -name '*_test.go' -exec cksum {} + 2>/dev/null || true
    find brand -type f -exec cksum {} + 2>/dev/null || true
  } | sort | cksum | awk '{print $1}'
}

build_bin() {
  echo "[dev] building portrait..."
  rm -f "$BIN.next"
  if CGO_ENABLED=0 go build -tags purego -trimpath -o "$BIN.next" ./cmd/portrait; then
    if [ -f "$BIN" ]; then
      cp "$BIN" "$BIN.prev"
    fi
    mv "$BIN.next" "$BIN"
    return 0
  fi
  echo "[dev] build failed; the running node and shell keep their old binary" >&2
  return 1
}

wait_for_backend() {
  local i=0
  while [ "$i" -lt 200 ]; do
    if ! kill -0 "$backend_pid" 2>/dev/null; then
      echo "[dev] node exited during startup" >&2
      tail -n 30 "$DEV_DIR/backend.log" 2>/dev/null || true
      return 1
    fi
    if "$BIN" status --data-dir "$DATA_DIR" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
    i=$((i + 1))
  done
  echo "[dev] node did not become ready" >&2
  tail -n 40 "$DEV_DIR/backend.log" 2>/dev/null || true
  return 1
}

start_backend() {
  local args=(up --data-dir "$DATA_DIR" --name "$DEV_NAME" --ui-addr "$UI_ADDR" --mesh-addr "$MESH_ADDR")
  args+=(--ui-password "$UI_PASSWORD")
  if [ "$DEV_TUN" != "1" ]; then
    args+=(--no-tun)
  fi
  "$BIN" "${args[@]}" >"$DEV_DIR/backend.log" 2>&1 &
  backend_pid=$!
  if wait_for_backend; then
    echo "[dev] node ready at http://$UI_ADDR (log: build/.dev/backend.log)"
    return 0
  fi
  return 1
}

restart_backend() {
  stop_pid "$backend_pid" node
  backend_pid=""
  if start_backend; then
    return 0
  fi
  if [ -f "$BIN.prev" ]; then
    echo "[dev] new node did not start; rolling back to the previous binary" >&2
    cp "$BIN.prev" "$BIN"
    if start_backend; then
      return 0
    fi
  fi
  return 1
}

wait_for_web() {
  local i=0
  while [ "$i" -lt 200 ]; do
    if ! kill -0 "$web_pid" 2>/dev/null; then
      echo "[dev] Vite exited during startup" >&2
      return 1
    fi
    if curl -fsS "$WEB_URL/" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
    i=$((i + 1))
  done
  echo "[dev] Vite did not become ready" >&2
  return 1
}

start_web() {
  if [ ! -d web/node_modules ]; then
    echo "[dev] installing web dependencies..."
    (cd web && pnpm install)
  fi
  (
    cd web
    PORTRAIT_DEV_BRIDGE="$BRIDGE_URL" PORTRAIT_DEV_PROXY="$BRIDGE_URL" \
      pnpm dev --port "$WEB_PORT" --strictPort
  ) &
  web_pid=$!
  if wait_for_web; then
    echo "[dev] UI ready at $WEB_URL (HMR)"
    return 0
  fi
  return 1
}

start_shell() {
  "$BIN" app --attach --data-dir "$DATA_DIR" --bridge-addr "$BRIDGE_ADDR" --ui-url "$WEB_URL" \
    >"$DEV_DIR/shell.log" 2>&1 &
  shell_pid=$!
  sleep 0.5
  if ! kill -0 "$shell_pid" 2>/dev/null; then
    echo "[dev] desktop shell exited during startup" >&2
    tail -n 30 "$DEV_DIR/shell.log" 2>/dev/null || true
    return 1
  fi
  echo "[dev] window and tray are up (log: build/.dev/shell.log)"
  echo "[dev] Go changes restart only the node"
  return 0
}

need go
need curl
if [ "$MODE" != "--backend-only" ]; then
  need pnpm
fi

mkdir -p "$DEV_DIR" "$DATA_DIR"

build_bin || exit 1

if "$BIN" status --data-dir "$DATA_DIR" >/dev/null 2>&1; then
  echo "[dev] a node is already running with $DATA_DIR; stop it first" >&2
  exit 1
fi

if [ "$MODE" = "--backend-only" ]; then
  start_backend || exit 1
  echo "[dev] backend-only mode; Ctrl-C stops it"
  while kill -0 "$backend_pid" 2>/dev/null; do
    sleep 1
  done
  exit 0
fi

start_web || exit 1
start_backend || exit 1
start_shell || exit 1

last_go=$(fingerprint)
last_shell=$(shell_fingerprint)

echo "[dev] edit web/src -> HMR; edit Go -> node restarts in place"
echo "[dev] force a window/tray restart: touch build/.dev/restart-shell"

while :; do
  if ! kill -0 "$shell_pid" 2>/dev/null; then
    echo "[dev] window/tray closed; stopping"
    exit 0
  fi
  if ! kill -0 "$web_pid" 2>/dev/null; then
    echo "[dev] Vite exited; stopping" >&2
    exit 1
  fi
  if ! kill -0 "$backend_pid" 2>/dev/null; then
    echo "[dev] node exited; starting it again" >&2
    backend_pid=""
    start_backend || true
  fi

  force_shell=""
  if [ -f "$DEV_DIR/restart-shell" ]; then
    rm -f "$DEV_DIR/restart-shell"
    force_shell=1
  fi

  current_go=$(fingerprint)
  if [ "$current_go" != "$last_go" ]; then
    last_go=$current_go
    if build_bin; then
      current_shell=$(shell_fingerprint)
      if [ "$current_shell" != "$last_shell" ] || [ -n "$force_shell" ]; then
        last_shell=$current_shell
        echo "[dev] shell code changed; restarting window and tray"
        stop_pid "$shell_pid" shell
        restart_backend || exit 1
        start_shell || exit 1
      else
        restart_backend || exit 1
      fi
    fi
  elif [ -n "$force_shell" ]; then
    echo "[dev] restarting window and tray"
    stop_pid "$shell_pid" shell
    start_shell || exit 1
  fi

  sleep 0.6
done
