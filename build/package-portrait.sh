#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

OS=${1:?usage: package-portrait.sh <os> <arch> <bundle-dir>}
ARCH=${2:?}
BUNDLE=${3:?}
VERSION=${PORTRAIT_VERSION:-$(sh "$ROOT/build/version.sh")}
SHORT_VERSION=${PORTRAIT_SHORT_VERSION:-$VERSION}
SHORT_VERSION=$(printf '%s' "$SHORT_VERSION" | tr -cd '0-9A-Za-z.')
NFPM="$ROOT/build/.tools/nfpm"
MKDmg="$ROOT/build/.tools/mkdmg"

mkdir -p "$ROOT/dist"

case "$OS" in
  darwin)
    APP="$BUNDLE/Portrait.app"
    OUT="$ROOT/dist/Portrait-$VERSION-macos-$ARCH.dmg"
    rm -f "$OUT"
    if [ ! -x "$MKDmg" ]; then
      echo "mkdmg is not installed; run task tools" >&2
      exit 1
    fi
    # mkdmg leaves Backend at BackendAuto: hdiutil on macOS, pure Go elsewhere.
    "$MKDmg" \
      -volname Portrait \
      -app "$APP" \
      -output "$OUT" \
      -applications-symlink=true \
      -volume-icon "$ROOT/brand/icon-1024.png" \
      -file-icon "$ROOT/brand/icon-1024.png" \
      -bg-color "0.96,0.96,0.98" \
      -width 600 -height 400 \
      -icon-size 128 -x 160 -y 120
    ;;
  windows)
    NAME=$(basename "$BUNDLE")
    OUT_ZIP="$ROOT/dist/Portrait-$VERSION-windows-$ARCH.zip"
    rm -f "$OUT_ZIP"
    (cd "$ROOT/dist/bundle" && zip -qr "$OUT_ZIP" "$NAME")

    TMP=$(mktemp -d)
    trap 'rm -rf "$TMP"' EXIT
    CONFIG="$TMP/nfpm.yaml"
    MSI_ARCH="$ARCH"
    if [ "$MSI_ARCH" = "amd64" ]; then MSI_ARCH=x64; fi
    sed \
      -e "s|@ARCH@|$ARCH|g" \
      -e "s|@MSI_ARCH@|$MSI_ARCH|g" \
      -e "s|@VERSION@|$SHORT_VERSION|g" \
      -e "s|@BUNDLE@|$BUNDLE|g" \
      "$ROOT/build/windows/nfpm.yaml.in" >"$CONFIG"
    if [ ! -x "$NFPM" ]; then
      echo "nfpm is not installed; run task tools" >&2
      exit 1
    fi
    OUT="$ROOT/dist/Portrait-$VERSION-windows-$ARCH.msi"
    "$NFPM" package --config "$CONFIG" --packager msi \
      --target "$OUT"
    ;;
  linux)
    NAME=$(basename "$BUNDLE")
    OUT="$ROOT/dist/$NAME-$VERSION.tar.gz"
    rm -f "$OUT"
    (cd "$ROOT/dist/bundle" && tar -czf "$OUT" "$NAME")

    TMP=$(mktemp -d)
    trap 'rm -rf "$TMP"' EXIT
    CONFIG="$TMP/nfpm.yaml"
    sed \
      -e "s|@ARCH@|$ARCH|g" \
      -e "s|@VERSION@|$SHORT_VERSION|g" \
      -e "s|@BUNDLE@|$BUNDLE|g" \
      "$ROOT/build/linux/nfpm.yaml.in" >"$CONFIG"
    if [ ! -x "$NFPM" ]; then
      echo "nfpm is not installed; run task tools" >&2
      exit 1
    fi
    for packager in deb rpm; do
      "$NFPM" package --config "$CONFIG" --packager "$packager" \
        --target "$ROOT/dist/$NAME-$VERSION.$packager"
    done
    ;;
  *)
    echo "unsupported desktop OS: $OS" >&2
    exit 2
    ;;
esac

echo "$OUT"
