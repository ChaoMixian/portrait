#!/bin/sh
# Package Portrait as a native macOS .app bundle (Pure Go Wails v3, zero CGO).
# Lives under build/ with the other packaging and development entry points.
set -eu

ROOT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
ARCH="${1:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) GOARCH=arm64 ;;
  x86_64|amd64)  GOARCH=amd64 ;;
  *) echo "unsupported arch: $ARCH" >&2; exit 1 ;;
esac

VERSION=${PORTRAIT_VERSION:-$(sh "$ROOT_DIR/build/version.sh")}
VERSION=$(printf '%s' "$VERSION" | tr -cd '0-9A-Za-z._+-')
SHORT_VERSION=${PORTRAIT_SHORT_VERSION:-$(sh "$ROOT_DIR/build/version.sh")}
SHORT_VERSION=$(printf '%s' "$SHORT_VERSION" | tr -cd '0-9A-Za-z._+-')
BUILD=${PORTRAIT_BUILD:-1}
BUILD=$(printf '%s' "$BUILD" | tr -cd '0-9')
[ -n "$BUILD" ] || BUILD=1
COMMIT=${PORTRAIT_COMMIT:-$(git -C "$ROOT_DIR" rev-parse --short HEAD 2>/dev/null || echo dev)}
if [ -z "${PORTRAIT_COMMIT:-}" ] && ! git -C "$ROOT_DIR" diff-index --quiet HEAD -- 2>/dev/null; then
  COMMIT="$COMMIT-dirty"
fi
BUILD_TIME=${PORTRAIT_BUILD_TIME:-$(date -u +"%Y-%m-%dT%H:%M:%SZ")}
BUNDLE_ID=${PORTRAIT_BUNDLE_ID:-io.portrait.mesh}
MIN_MACOS=${PORTRAIT_MIN_MACOS:-13.0}

APP_DIR=${PORTRAIT_APP_DIR:-"$ROOT_DIR/dist/Portrait.app"}
ICON_SRC="$ROOT_DIR/brand/icon-1024.png"
ICON_DOC="$ROOT_DIR/build/darwin/AppIcon.icon"
ICON_CAR="$ROOT_DIR/build/darwin/Assets.car"
ICON_ICNS="$ROOT_DIR/build/darwin/Portrait.icns"
ICON_NAME="AppIcon"
ICONSET_DIR=$(mktemp -d "${TMPDIR:-/tmp}/portrait-iconset.XXXXXX")
CATALOG_DIR=$(mktemp -d "${TMPDIR:-/tmp}/portrait-catalog.XXXXXX")
trap 'rm -rf "$ICONSET_DIR" "$CATALOG_DIR"' EXIT

if [ "${PORTRAIT_SKIP_WEB:-0}" != "1" ]; then
  echo "Building web assets..."
  (cd "$ROOT_DIR/web" && pnpm build >/dev/null)
fi

rm -rf "$APP_DIR"
mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"

if [ -n "${PORTRAIT_APP_BINARY:-}" ]; then
  echo "Using prebuilt Portrait binary..."
  cp "$PORTRAIT_APP_BINARY" "$APP_DIR/Contents/MacOS/portrait"
else
  echo "Building Portrait (darwin/$GOARCH purego)..."
  (cd "$ROOT_DIR" && CGO_ENABLED=0 GOOS=darwin GOARCH="$GOARCH" go build \
    -tags purego \
    -trimpath \
    -ldflags "-s -w -X portrait/internal/buildinfo.Version=$VERSION -X portrait/internal/buildinfo.Build=$BUILD -X portrait/internal/buildinfo.Commit=$COMMIT -X portrait/internal/buildinfo.BuildTime=$BUILD_TIME" \
    -o "$APP_DIR/Contents/MacOS/portrait" ./cmd/portrait)
fi
chmod 755 "$APP_DIR/Contents/MacOS/portrait"

HAVE_NATIVE_ICON=0
if [ -f "$ICON_CAR" ]; then
  cp "$ICON_CAR" "$APP_DIR/Contents/Resources/Assets.car"
  HAVE_NATIVE_ICON=1
elif [ -d "$ICON_DOC" ] && command -v actool >/dev/null 2>&1 && actool --version >/dev/null 2>&1; then
  echo "Compiling $ICON_NAME from build/darwin/AppIcon.icon..."
  rm -f "$APP_DIR/Contents/Resources/Assets.car"
  if actool --compile "$APP_DIR/Contents/Resources" \
      --platform macosx \
      --minimum-deployment-target 13.0 \
      --target-device mac \
      --app-icon "$ICON_NAME" \
      --output-partial-info-plist "$CATALOG_DIR/icon-partial.plist" \
      "$ICON_DOC" >/dev/null 2>&1 \
      && [ -f "$APP_DIR/Contents/Resources/Assets.car" ]; then
    HAVE_NATIVE_ICON=1
  else
    rm -f "$APP_DIR/Contents/Resources/Assets.car"
    echo "actool could not build the icon document; falling back to .icns" >&2
  fi
fi

if [ -f "$ICON_ICNS" ]; then
  cp "$ICON_ICNS" "$APP_DIR/Contents/Resources/Portrait.icns"
elif command -v sips >/dev/null 2>&1 \
    && command -v iconutil >/dev/null 2>&1 \
    && [ -f "$ICON_SRC" ]; then
  echo "Generating Portrait.icns..."
  SET="$ICONSET_DIR/Portrait.iconset"
  mkdir -p "$SET"
  sips -z 16 16     "$ICON_SRC" --out "$SET/icon_16x16.png"      >/dev/null
  sips -z 32 32     "$ICON_SRC" --out "$SET/icon_16x16@2x.png"   >/dev/null
  sips -z 32 32     "$ICON_SRC" --out "$SET/icon_32x32.png"      >/dev/null
  sips -z 64 64     "$ICON_SRC" --out "$SET/icon_32x32@2x.png"   >/dev/null
  sips -z 128 128   "$ICON_SRC" --out "$SET/icon_128x128.png"    >/dev/null
  sips -z 256 256   "$ICON_SRC" --out "$SET/icon_128x128@2x.png" >/dev/null
  sips -z 256 256   "$ICON_SRC" --out "$SET/icon_256x256.png"    >/dev/null
  sips -z 512 512   "$ICON_SRC" --out "$SET/icon_256x256@2x.png" >/dev/null
  sips -z 512 512   "$ICON_SRC" --out "$SET/icon_512x512.png"    >/dev/null
  cp "$ICON_SRC" "$SET/icon_512x512@2x.png"
  iconutil -c icns "$SET" -o "$APP_DIR/Contents/Resources/Portrait.icns"
fi

sed \
  -e "s|@VERSION@|$SHORT_VERSION|g" \
  -e "s|@BUILD@|$BUILD|g" \
  -e "s|@BUNDLE_ID@|$BUNDLE_ID|g" \
  -e "s|@MIN_MACOS@|$MIN_MACOS|g" \
  "$ROOT_DIR/build/darwin/Info.plist.in" >"$APP_DIR/Contents/Info.plist"

if [ "$HAVE_NATIVE_ICON" -eq 1 ]; then
  PLIST="$APP_DIR/Contents/Info.plist"
  awk -v icon="$ICON_NAME" '
    /<\/dict>/ && !inserted {
      print "  <key>CFBundleIconName</key>"
      print "  <string>" icon "</string>"
      inserted = 1
    }
    { print }
  ' "$PLIST" >"$PLIST.tmp"
  mv "$PLIST.tmp" "$PLIST"
  echo "Native icon: Assets.car (light/dark/tinted)"
else
  echo "Native icon: .icns fallback"
fi

cp "$ROOT_DIR/THIRD_PARTY_NOTICES.md" "$APP_DIR/Contents/Resources/"

if command -v plutil >/dev/null 2>&1; then
  plutil -lint "$APP_DIR/Contents/Info.plist" >/dev/null
fi

python3 "$ROOT_DIR/build/bundle-bun.py" darwin "$GOARCH" "$APP_DIR/Contents/Resources/runtime"

if command -v codesign >/dev/null 2>&1; then
  SIGN_IDENTITY="${PORTRAIT_CODESIGN_IDENTITY:-}"
  SIGN_LABEL=""
  if [ -z "$SIGN_IDENTITY" ] && command -v security >/dev/null 2>&1; then
    IDENTITIES=$(security find-identity -v -p codesigning 2>/dev/null || true)
    for pattern in "Developer ID Application:" "Apple Development:" "Portrait Local Dev"; do
      MATCH=$(printf '%s\n' "$IDENTITIES" | grep "$pattern" | head -n 1 || true)
      if [ -n "$MATCH" ]; then
        SIGN_IDENTITY=$(printf '%s\n' "$MATCH" | awk '{print $2}')
        SIGN_LABEL=$(printf '%s\n' "$MATCH" | sed -n 's/.*"\(.*\)".*/\1/p')
        break
      fi
    done
  fi

  if [ -n "$SIGN_IDENTITY" ] && [ "$SIGN_IDENTITY" != "-" ]; then
    if codesign --force --deep --sign "$SIGN_IDENTITY" --identifier "$BUNDLE_ID" "$APP_DIR" >/dev/null 2>&1; then
      echo "Signed: ${SIGN_LABEL:-$SIGN_IDENTITY} (TCC permissions persist across rebuilds)"
    else
      echo "Warning: failed to sign with ${SIGN_LABEL:-$SIGN_IDENTITY}, falling back to ad-hoc signing" >&2
      codesign --force --deep --sign - --identifier "$BUNDLE_ID" "$APP_DIR" >/dev/null 2>&1 || true
    fi
  else
    codesign --force --deep --sign - --identifier "$BUNDLE_ID" "$APP_DIR" >/dev/null 2>&1 || true
    echo "Signed: ad-hoc (set PORTRAIT_CODESIGN_IDENTITY or add a Code Signing cert to persist TCC permissions)"
  fi
fi

echo "Packaged: $APP_DIR"
