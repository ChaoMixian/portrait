#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

UI_ADDR=${PORTRAIT_DEV_UI_ADDR:-127.0.0.1:17070}
DATA_DIR=${PORTRAIT_DEV_DATA_DIR:-.dev-data}
UI_PASSWORD=${PORTRAIT_DEV_UI_PASSWORD:-portrait}

BUILD_DIR=$(mktemp -d "${TMPDIR:-/tmp}/portrait-dev.XXXXXX")
build_seq=0
backend_pid=""

cleanup() {
  if [ -n "$backend_pid" ]; then
    kill "$backend_pid" 2>/dev/null || true
    wait "$backend_pid" 2>/dev/null || true
    backend_pid=""
  fi
}

trap cleanup EXIT INT TERM

fingerprint() {
  find cmd internal web -type f -name '*.go' -exec cksum {} + 2>/dev/null
  cksum go.mod go.sum 2>/dev/null
}

start_backend() {
  build_seq=$((build_seq + 1))
  binary="$BUILD_DIR/portrait-$build_seq"

  echo "[dev] building backend..."
  if ! go build -o "$binary" ./cmd/portrait; then
    echo "[dev] build failed, keeping the previous backend running"
    return 1
  fi

  cleanup
  PORTRAIT_DATA_DIR="$DATA_DIR" PORTRAIT_UI_PASSWORD="$UI_PASSWORD" \
    "$binary" up --ui-addr "$UI_ADDR" &
  backend_pid=$!
  echo "[dev] backend reloaded (pid $backend_pid)"
}

last=""
while :; do
  current=$(fingerprint)
  if [ "$current" != "$last" ]; then
    last="$current"
    start_backend || true
  fi
  sleep 1
done
