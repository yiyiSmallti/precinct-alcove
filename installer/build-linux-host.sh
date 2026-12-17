#!/usr/bin/env bash
# Build a portable host, with the same Node and Index runtime as the desktop.
# Usage: installer/build-linux-host.sh linux-amd64|linux-arm64
set -euo pipefail
cd "$(dirname "$0")/.."
target=${1:?expected linux-amd64 or linux-arm64}
case "$target" in
  linux-amd64|linux-arm64) ;;
  *) echo "unsupported target: $target" >&2; exit 2 ;;
esac
version=$(node -p 'require("./mygo.json").version')
out=build/$target
name=alcove-host-$version-$target.tar.gz
mkdir -p "$out"
stage=$(mktemp -d "$out/.host.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
export ALCOVE_HOST_RUNTIME=$PWD/$stage/runtime
installer/stage-runtime.sh "$target"
GOOS=linux GOARCH=${target#linux-} CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.Version=$version" -o "$stage/alcove" ./cmd/alcove
test -x "$stage/runtime/node"
test -f "$stage/runtime/index/bin.js"
test -d "$stage/runtime/node_modules/@earendil-works/pi-ai"
cp LICENSE "$stage/"
tar -czf "$out/$name" -C "$stage" alcove LICENSE runtime
(cd "$out" && shasum -a 256 "$name") > build/SHA256SUMS
