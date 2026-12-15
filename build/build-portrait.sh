#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

OS=${1:-$(go env GOOS)}
ARCH=${2:-$(go env GOARCH)}
EXT=
if [ "$OS" = "windows" ]; then
  EXT=.exe
fi
OUT=${3:-"bin/portrait$EXT"}
VERSION=${PORTRAIT_VERSION:-$(sh ./build/version.sh)}
SHORT_VERSION=${PORTRAIT_SHORT_VERSION:-$(sh ./build/short-version.sh)}

mkdir -p "$(dirname "$OUT")"

if [ "$OS" = "windows" ]; then
  WINRES="$ROOT/build/.tools/go-winres"
  if [ ! -x "$WINRES" ]; then
    echo "go-winres is not installed; run task tools" >&2
    exit 1
  fi
  "$WINRES" make \
    --in build/windows/winres.json \
    --arch "$ARCH" \
    --out cmd/portrait/rsrc \
    --file-version "$SHORT_VERSION" \
    --product-version "$SHORT_VERSION"
  trap 'rm -f cmd/portrait/rsrc_windows_*.syso' EXIT
fi

CGO_ENABLED=0 GOOS="$OS" GOARCH="$ARCH" go build \
  -tags purego \
  -trimpath \
  -ldflags "-s -w -X portrait/internal/buildinfo.Version=$VERSION" \
  -o "$OUT" ./cmd/portrait

echo "built $OUT"
