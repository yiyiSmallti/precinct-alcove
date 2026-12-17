#!/usr/bin/env bash
# Build a portable host, with the same Node, Index runtime and first-party
# plugins as the desktop.
# Usage: installer/build-linux-host.sh linux-amd64|linux-arm64
#
#   MYGO_UPDATER_PRIVATE_KEY  the desktop's update key, which signs the package
#                             (default: the file `go tool mygo keygen` wrote);
#                             without one the package is not signed, and no
#                             Alcove downloads it
#   installer/stage-plugins.sh lists what the plugins need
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
installer/stage-plugins.sh "$target"
GOOS=linux GOARCH=${target#linux-} CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.Version=$version" -o "$stage/alcove" ./cmd/alcove
test -x "$stage/runtime/node"
test -f "$stage/runtime/index/bin.js"
test -d "$stage/runtime/node_modules/@earendil-works/pi-ai"
for plugin in dovetail daily cloister pi codex dsh pstack; do
  compgen -G "$stage/runtime/plugins/precinct-$plugin-*.tgz.sig" >/dev/null \
    || { echo "build-linux-host: no $plugin plugin" >&2; exit 1; }
done
cp LICENSE "$stage/"
tar -czf "$out/$name" -C "$stage" alcove LICENSE runtime
files=("$name")
key="$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ] && [ -f "$key" ]; then
  MYGO_UPDATER_PRIVATE_KEY=$(cat "$key")
  export MYGO_UPDATER_PRIVATE_KEY
fi
rm -f "$out/$name.sig"
if [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  go run ./cmd/sign-host "$out/$name"
  files+=("$name.sig")
else
  echo "build-linux-host: not signed: set MYGO_UPDATER_PRIVATE_KEY" >&2
fi
(cd "$out" && shasum -a 256 "${files[@]}") > build/SHA256SUMS
