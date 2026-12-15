#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
. "$ROOT/build/build-info.sh"
go run ./build/android
SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
NDK="${ANDROID_NDK_HOME:-$SDK/ndk/29.0.14206865}"
case "$(uname -s)" in
 Darwin) host=darwin-x86_64 ;;
 Linux) host=linux-x86_64 ;;
 *) echo 'Build Android on macOS or Linux with the Android NDK.' >&2; exit 1 ;;
esac
case "${ARCH:-arm64}" in
 arm64) abi=arm64-v8a; compiler=aarch64-linux-android26-clang; arch=arm64 ;;
 amd64) abi=x86_64; compiler=x86_64-linux-android26-clang; arch=amd64 ;;
 *) echo 'ARCH must be arm64 or amd64' >&2; exit 1 ;;
esac
export CC="$NDK/toolchains/llvm/prebuilt/$host/bin/$compiler"
if [ ! -x "$CC" ]; then echo "Android NDK compiler missing: $CC" >&2; exit 1; fi
export ANDROID_HOME="$SDK" GOOS=android GOARCH="$arch" CGO_ENABLED=1
OUT="$ROOT/build/android/generated/project"
mkdir -p "$OUT/app/src/main/jniLibs/$abi"
go build -trimpath -ldflags "$BUILD_LDFLAGS" -modfile build/android/generated/android.mod -tags production,with_gvisor -buildmode=c-shared -o "$OUT/app/src/main/jniLibs/$abi/libwails.so" ./cmd/portrait-mobile
if [ -z "${JAVA_HOME:-}" ] && [ -d '/Applications/Android Studio.app/Contents/jbr/Contents/Home' ]; then
 export JAVA_HOME='/Applications/Android Studio.app/Contents/jbr/Contents/Home'
fi
cd "$OUT"
./gradlew --no-daemon "${GRADLE_TASK:-assembleDebug}"

case "${GRADLE_TASK:-assembleDebug}" in
  assembleDebug) artifact=app/build/outputs/apk/debug/app-debug.apk; kind=debug; ext=apk ;;
  assembleRelease) artifact=app/build/outputs/apk/release/app-release.apk; kind=release; ext=apk ;;
  bundleRelease) artifact=app/build/outputs/bundle/release/app-release.aab; kind=release; ext=aab ;;
  *) exit 0 ;;
esac
mkdir -p "$ROOT/dist"
destination="$ROOT/dist/Portrait-$VERSION-android-$arch-$kind.$ext"
cp "$artifact" "$destination"
printf 'built %s\n' "$destination"
