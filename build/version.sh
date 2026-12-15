#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

version=$(git describe --tags --always --dirty 2>/dev/null || true)
if [ -z "$version" ]; then
  version=0.1.0
fi

printf '%s' "$version" | tr -cd '0-9A-Za-z._+-'
