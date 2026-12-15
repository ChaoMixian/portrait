#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

version=$(awk -F'"' '/^[[:space:]]*Version[[:space:]]*=/{print $2; exit}' internal/buildinfo/version.go)
if [ -z "$version" ]; then
  echo "could not read Version from internal/buildinfo/version.go" >&2
  exit 1
fi

printf '%s' "$version" | tr -cd '0-9A-Za-z._+-'
