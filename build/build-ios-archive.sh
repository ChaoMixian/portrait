#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
. "$ROOT/build/build-info.sh"
case "$1" in
  portraitui) package=./cmd/portrait-mobile ;;
  portraitvpn) package=./cmd/portrait-vpn ;;
  *) exit 2 ;;
esac
sdk=iphonesimulator
if [ -n "$PLATFORM_NAME" ]; then sdk="$PLATFORM_NAME"; fi
sdk_path=$(xcrun --sdk "$sdk" --show-sdk-path)
target="arm64-apple-ios15.0"
if [ "$sdk" = iphonesimulator ]; then target="$target-simulator"; fi
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
export CC="$(xcrun --sdk "$sdk" --find clang)"
export CGO_CFLAGS="-isysroot $sdk_path -target $target"
export CGO_LDFLAGS="-isysroot $sdk_path -target $target"
export SDKROOT="$sdk_path"
mkdir -p "$BUILT_PRODUCTS_DIR"
go build -trimpath -ldflags "$BUILD_LDFLAGS" -tags production,with_gvisor -buildmode=c-archive -o "$BUILT_PRODUCTS_DIR/$1.a" "$package"
