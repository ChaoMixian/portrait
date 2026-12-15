#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
. "$ROOT/build/build-info.sh"
go run ./build/ios
sdk="${IOS_SDK:-iphonesimulator}"
if [ "$sdk" = iphoneos ]; then
 : "${DEVELOPMENT_TEAM:?Set DEVELOPMENT_TEAM to your Apple team ID for a signed device build}"
 xcodebuild -project build/ios/generated/project/Portrait.xcodeproj -scheme Portrait -configuration "${CONFIGURATION:-Debug}" -sdk iphoneos -destination 'generic/platform=iOS' -derivedDataPath build/ios/generated/DerivedData DEVELOPMENT_TEAM="$DEVELOPMENT_TEAM" build
else
 xcodebuild -project build/ios/generated/project/Portrait.xcodeproj -scheme Portrait -configuration "${CONFIGURATION:-Debug}" -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' -derivedDataPath build/ios/generated/DerivedData CODE_SIGNING_ALLOWED=NO build
fi
bundle="$ROOT/dist/bundle/ios-$sdk-arm64"
mkdir -p "$bundle"
ditto "$ROOT/build/ios/generated/DerivedData/Build/Products/${CONFIGURATION:-Debug}-$sdk/Portrait.app" "$bundle/Portrait.app"
printf 'built %s\n' "$bundle/Portrait.app"
