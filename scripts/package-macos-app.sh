#!/bin/sh
# Package Portrait as a native macOS .app bundle (Pure Go Wails v3, zero CGO).
set -eu

ROOT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
ARCH="${1:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) GOARCH=arm64 ;;
  x86_64|amd64)  GOARCH=amd64 ;;
  *) echo "unsupported arch: $ARCH" >&2; exit 1 ;;
esac

APP_DIR="$ROOT_DIR/dist/Portrait.app"
ICON_SRC="$ROOT_DIR/brand/icon-dark-1024.png"
ICON_DOC="$ROOT_DIR/brand/Portrait.icon"
ICON_NAME="Portrait"
ICONSET_DIR=$(mktemp -d "${TMPDIR:-/tmp}/portrait-iconset.XXXXXX")
CATALOG_DIR=$(mktemp -d "${TMPDIR:-/tmp}/portrait-catalog.XXXXXX")
trap 'rm -rf "$ICONSET_DIR" "$CATALOG_DIR"' EXIT

echo "Building web assets..."
(cd "$ROOT_DIR/web" && pnpm build >/dev/null)

echo "Building Portrait (darwin/$GOARCH purego)..."
mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"
(cd "$ROOT_DIR" && CGO_ENABLED=0 GOOS=darwin GOARCH="$GOARCH" go build -tags purego -trimpath -ldflags "-s -w" -o "$APP_DIR/Contents/MacOS/portrait" ./cmd/portrait)
chmod 755 "$APP_DIR/Contents/MacOS/portrait"

HAVE_NATIVE_ICON=0
if [ -d "$ICON_DOC" ] && command -v actool >/dev/null 2>&1 && actool --version >/dev/null 2>&1; then
  echo "Compiling $ICON_NAME from brand/Portrait.icon..."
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

if [ "$HAVE_NATIVE_ICON" -eq 0 ] \
    && command -v sips >/dev/null 2>&1 \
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

cat > "$APP_DIR/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>Portrait</string>
  <key>CFBundleExecutable</key>
  <string>portrait</string>
  <key>CFBundleIconFile</key>
  <string>Portrait</string>
  <key>CFBundleIdentifier</key>
  <string>io.portrait.mesh</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>Portrait</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>0.1.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST

if [ "$HAVE_NATIVE_ICON" -eq 1 ]; then
  /usr/libexec/PlistBuddy -c "Add :CFBundleIconName string $ICON_NAME" "$APP_DIR/Contents/Info.plist" >/dev/null
  echo "Native icon: Assets.car (light/dark/tinted)"
else
  echo "Native icon: .icns fallback"
fi

if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP_DIR" >/dev/null 2>&1 || true
fi

echo "Packaged: $APP_DIR"
