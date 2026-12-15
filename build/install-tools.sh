#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
TOOLS="$ROOT/build/.tools"

mkdir -p "$TOOLS"
cd "$ROOT/build/tools"

install_tool() {
  name=$1
  package=$2
  attempt=1
  while [ "$attempt" -le 3 ]; do
    if GOBIN="$TOOLS" go install "$package"; then
      return
    fi
    attempt=$((attempt + 1))
    sleep 2
  done
  echo "could not install $name into build/.tools" >&2
  exit 1
}

install_tool mkdmg github.com/leaanthony/dmg/cmd/mkdmg
install_tool nfpm github.com/goreleaser/nfpm/v2/cmd/nfpm
install_tool go-winres github.com/tc-hib/go-winres

printf 'installed build tools in %s\n' "$TOOLS"
