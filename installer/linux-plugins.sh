#!/usr/bin/env bash
# Repacks built first-party plugins for a Linux host: each gets a sidecar for
# its CPU instead of the macOS and Windows ones. The plugins' own builds make
# no arm64 sidecars, and for some no Linux ones.
#
#   installer/linux-plugins.sh amd64|arm64 <folder of .tgz> <destination>
#
# installer/stage-plugins.sh calls it with DOVETAIL_DIR and RUNTIMES_DIR set
# to the checkouts it built the packages from, and signs the result.
set -euo pipefail
arch=${1:?expected amd64 or arm64}
from=$(cd "${2:?expected the folder of built plugins}" && pwd)
mkdir -p "${3:?expected a destination}"
dest=$(cd "$3" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for tgz in "$from"/*.tgz; do
  x=$tmp/$(basename "$tgz" .tgz)
  mkdir -p "$x" && tar -xzf "$tgz" -C "$x"
  x=$x/package
  name=$(node -p 'require(process.argv[1]).name' "$x/package.json")
  version=$(node -p 'require(process.argv[1]).version' "$x/package.json")
  # A plugin without a program of its own (pstack) runs anywhere.
  if [ "$(node -p 'Object.keys(require(process.argv[1]).alcove.sidecar || {}).length' "$x/package.json")" = 0 ]; then
    cp "$tgz" "$dest/"
    continue
  fi
  id=${name#@precinct/}
  flags="-s -w -X main.version=$version"
  case $name in
    @precinct/dovetail | @precinct/daily | @precinct/cloister)
      bin=$id-sidecar-linux src=${DOVETAIL_DIR:?} main=./plugins/alcove/$id/sidecar
      [ "$id" != dovetail ] || flags="$flags -X main.defaultIndex=${DOVETAIL_DEFAULT_INDEX:-}" ;;
    @precinct/pi | @precinct/codex | @precinct/dsh)
      bin=managed-runtime-linux src=${RUNTIMES_DIR:?} main=.
      flags="$flags -X main.providerID=$id" ;;
    *) echo "linux-plugins: no Linux sidecar known for $name" >&2; exit 1 ;;
  esac
  rm -rf "$x/bin" && mkdir "$x/bin"
  (cd "$src" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags "$flags" -o "$x/bin/$bin" "$main")
  node -e '
    const fs = require("fs"), [file, bin] = process.argv.slice(1)
    const pkg = JSON.parse(fs.readFileSync(file, "utf8"))
    pkg.alcove.sidecar = { linux: "bin/" + bin }
    fs.writeFileSync(file, JSON.stringify(pkg, null, 2) + "\n")
  ' "$x/package.json" "$bin"
  (cd "$x" && npm pack --silent --ignore-scripts --pack-destination "$dest" >/dev/null)
done
