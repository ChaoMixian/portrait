#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

OS=${1:?usage: bundle-portrait.sh <os> <arch> <binary> <out-dir>}
ARCH=${2:?}
BIN=${3:?}
OUT=${4:?}
VERSION=${PORTRAIT_VERSION:-$(sh "$ROOT/build/version.sh")}
SHORT_VERSION=${PORTRAIT_SHORT_VERSION:-$VERSION}
SHORT_VERSION=$(printf '%s' "$SHORT_VERSION" | tr -cd '0-9A-Za-z._+-')
BUILD_NUMBER=${PORTRAIT_BUILD:-1}

rm -rf "$OUT"
mkdir -p "$OUT"

case "$OS" in
  darwin)
    PORTRAIT_APP_DIR="$OUT/Portrait.app" \
    PORTRAIT_APP_BINARY="$BIN" \
    PORTRAIT_SKIP_WEB=1 \
    PORTRAIT_VERSION="$VERSION" \
    PORTRAIT_SHORT_VERSION="$SHORT_VERSION" \
    PORTRAIT_BUILD="$BUILD_NUMBER" \
      sh "$ROOT/build/package-macos-app.sh" "$ARCH"
    ;;
  linux)
    cp "$BIN" "$OUT/portrait"
    python3 "$ROOT/build/bundle-bun.py" "$OS" "$ARCH" "$OUT/runtime"
    cp "$ROOT/build/linux/portrait.desktop" "$OUT/portrait.desktop"
    mkdir -p "$OUT/icons"
    cp "$ROOT/build/linux/icons/256x256/apps/portrait.png" "$OUT/icons/portrait.png"
    cp "$ROOT/THIRD_PARTY_NOTICES.md" "$OUT/"
    printf 'Portrait %s\n' "$VERSION" >"$OUT/README.txt"
    ;;
  windows)
    cp "$BIN" "$OUT/portrait.exe"
    python3 "$ROOT/build/bundle-bun.py" "$OS" "$ARCH" "$OUT/runtime"
    cp "$ROOT/THIRD_PARTY_NOTICES.md" "$OUT/"
    printf 'Portrait %s\n' "$VERSION" >"$OUT/README.txt"
    ;;
  *)
    echo "unsupported desktop OS: $OS" >&2
    exit 2
    ;;
esac

echo "$OUT"
