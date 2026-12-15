#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$ROOT"
python3 build/mobile/prepare.py ios
sdk="${IOS_SDK:-iphonesimulator}"
if [ "$sdk" = iphoneos ]; then
 : "${DEVELOPMENT_TEAM:?Set DEVELOPMENT_TEAM to your Apple team ID for a signed device build}"
 exec xcodebuild -project build/.mobile/ios/Portrait.xcodeproj -scheme Portrait -configuration "${CONFIGURATION:-Debug}" -sdk iphoneos -destination 'generic/platform=iOS' -derivedDataPath build/.mobile/DerivedData DEVELOPMENT_TEAM="$DEVELOPMENT_TEAM" build
fi
exec xcodebuild -project build/.mobile/ios/Portrait.xcodeproj -scheme Portrait -configuration "${CONFIGURATION:-Debug}" -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' -derivedDataPath build/.mobile/DerivedData CODE_SIGNING_ALLOWED=NO build
