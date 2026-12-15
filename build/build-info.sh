#!/bin/sh
# Shared metadata defaults for desktop and native application builders.
VERSION=${PORTRAIT_VERSION:-$(sh "$ROOT/build/version.sh")}
SHORT_VERSION=${PORTRAIT_SHORT_VERSION:-$VERSION}
BUILD=${PORTRAIT_BUILD:-$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null || echo 1)}
COMMIT=${PORTRAIT_COMMIT:-$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo dev)}
if [ -z "${PORTRAIT_COMMIT:-}" ] && ! git -C "$ROOT" diff-index --quiet HEAD -- 2>/dev/null; then
  COMMIT="$COMMIT-dirty"
fi
BUILD_TIME=${PORTRAIT_BUILD_TIME:-$(date -u +"%Y-%m-%dT%H:%M:%SZ")}
export PORTRAIT_VERSION="$VERSION" PORTRAIT_SHORT_VERSION="$SHORT_VERSION"
export PORTRAIT_BUILD="$BUILD" PORTRAIT_COMMIT="$COMMIT" PORTRAIT_BUILD_TIME="$BUILD_TIME"
BUILD_LDFLAGS="-s -w -X portrait/internal/buildinfo.Version=$VERSION -X portrait/internal/buildinfo.Build=$BUILD -X portrait/internal/buildinfo.Commit=$COMMIT -X portrait/internal/buildinfo.BuildTime=$BUILD_TIME"
