#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

version=$(git describe --tags --abbrev=0 2>/dev/null || true)
version=${version#v}

case "$version" in
  [0-9]*.[0-9]*) ;;
  *) version=0.1.0 ;;
esac

printf '%s' "$version" | tr -cd '0-9A-Za-z._+-'
