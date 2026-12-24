#!/usr/bin/env bash
# Stages the runtime Alcove ships into resources/, where mygo build picks it
# up as runtime/ in the app's resources:
#
#   runtime/node[.exe]                       Node (official build)
#   runtime/node_modules/@earendil-works/pi-ai  Alcove-owned model payload
#   runtime/index/                           built-in Index runtime (@precinct/index)
#
# Usage: installer/stage-runtime.sh darwin-arm64|darwin-amd64|windows-amd64|linux-amd64|linux-arm64
#
# Runs on macOS or Linux (curl, tar, unzip, npm). Native optional packages
# are installed for the target, not for the build machine.
set -euo pipefail

NODE_VERSION=${NODE_VERSION:-24.11.1}
PI_AI_VERSION=1.8.0

plat=${1:?usage: stage-runtime.sh darwin-arm64|darwin-amd64|windows-amd64|linux-amd64|linux-arm64}
root=$(cd "$(dirname "$0")/.." && pwd)
cache=${ALCOVE_STAGE_CACHE:-$HOME/.cache/alcove-stage}
mkdir -p "$cache"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

sha256check() { # dir file.sha256
  (cd "$1" && if command -v sha256sum >/dev/null; then sha256sum -c "$2"; else shasum -a 256 -c "$2"; fi) >/dev/null
}

# node <dist> <dest dir>: the Node executable of an official build, checked
# against the release's SHASUMS256.txt.
node_exe() {
  local dist=$1 dest=$2 dir
  if [ ! -f "$cache/$dist" ]; then
    curl -fsSL -o "$cache/$dist.part" "https://nodejs.org/dist/v$NODE_VERSION/$dist"
    mv "$cache/$dist.part" "$cache/$dist"
  fi
  curl -fsSL "https://nodejs.org/dist/v$NODE_VERSION/SHASUMS256.txt" | grep " $dist\$" > "$cache/$dist.sha256"
  sha256check "$cache" "$dist.sha256"
  mkdir -p "$dest" "$tmp/x"
  rm -rf "${tmp:?}/x/"*
  case $dist in
    *.zip)    unzip -q "$cache/$dist" -d "$tmp/x"; dir=$tmp/x/${dist%.zip};    cp "$dir/node.exe" "$dest/" ;;
    *.tar.gz) tar -xzf "$cache/$dist" -C "$tmp/x"; dir=$tmp/x/${dist%.tar.gz}; cp "$dir/bin/node" "$dest/" ;;
  esac
  cp "$dir/LICENSE" "$tmp/NODE-LICENSE"
}

# modules <os> <cpu> <dest dir>: pi-ai and Index dependencies for the target.
modules() {
  mkdir -p "$3"
  # Index's own dependencies (web_fetch's HTML converter and address table) resolve
  # through ALCOVE_RUNTIME_MODULES too, so they install here beside pi-ai.
  local index_deps
  index_deps=$(node -p 'Object.entries(require(process.argv[1]).dependencies || {}).map(([k, v]) => `, ${JSON.stringify(k)}: ${JSON.stringify(v)}`).join("")' "${PRECINCT_INDEX_DIR:-$root/../precinct-index}/package.json")
  cat > "$3/package.json" <<JSON
{ "name": "alcove-runtime", "private": true,
  "dependencies": { "@earendil-works/pi-ai": "$PI_AI_VERSION", "playwright-core": "1.66.1"$index_deps } }
JSON
  (cd "$3" && npm install --no-audit --no-fund --omit=dev --ignore-scripts --os="$1" --cpu="$2" >/dev/null)
  # npm's records and shims are for the build machine.
  rm -rf "$3/package-lock.json" "$3/node_modules/.bin" "$3/node_modules/.package-lock.json"
  unhide "$3/node_modules"
  prune "$1" "$2" "$3/node_modules"
}

# Drop development files and prebuilds intended for other targets.
prune() {
  local nm=$3
  find "$nm" -type f \( -name '*.map' -o -name '*.d.ts' -o -name '*.d.mts' -o -name '*.d.cts' \
    -o -iname 'README*' -o -iname 'CHANGELOG*' -o -iname 'HISTORY*' \) -delete
  find "$nm" -type d -path '*/prebuilds/*' -prune ! -name "$1-$2" -exec rm -rf {} +
}

# unhide <node_modules>: mygo build leaves out every file whose name starts
# with a dot, so a package that loads one (pi-ai imports
# dist/providers/data/.manifest.json) breaks in the app. Such files are
# renamed to "dot<name>" and their references in the package's scripts
# rewritten; hidden files nothing refers to are left behind as before.
unhide() {
  node - "$1" <<'JS'
const fs = require('fs'), path = require('path')
const root = process.argv[2]
const pkgs = []
for (const d of fs.readdirSync(root)) {
  if (d.startsWith('.')) continue
  if (d.startsWith('@')) for (const s of fs.readdirSync(path.join(root, d))) pkgs.push(path.join(root, d, s))
  else pkgs.push(path.join(root, d))
}
const walk = (dir, out) => {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name)
    if (e.isDirectory()) { if (e.name !== 'node_modules') walk(p, out) } else if (e.isFile()) out.push(p)
  }
  return out
}
let n = 0
for (const pkg of pkgs) {
  const files = walk(pkg, [])
  const hidden = files.filter(f => path.basename(f).startsWith('.') && !f.split(path.sep).some(s => s === '.bin'))
  if (!hidden.length) continue
  const scripts = files.filter(f => /\.(c|m)?js$/.test(f))
  for (const h of hidden) {
    const name = path.basename(h)
    // "…/.name" or a bare ".name" in quotes (path.join(dir, '.name')).
    const pairs = []
    for (const q of ["'", '"', '`']) pairs.push(['/' + name + q, '/dot' + name + q], [q + name + q, q + 'dot' + name + q])
    const users = scripts.filter(f => { const s = fs.readFileSync(f, 'utf8'); return pairs.some(([a]) => s.includes(a)) })
    if (!users.length) continue
    fs.renameSync(h, path.join(path.dirname(h), 'dot' + name))
    for (const f of users) {
      let s = fs.readFileSync(f, 'utf8')
      for (const [a, b] of pairs) s = s.split(a).join(b)
      fs.writeFileSync(f, s)
    }
    console.log(`unhid ${path.relative(root, h)} (${users.length} script${users.length > 1 ? 's' : ''})`)
    n++
  }
}
if (!n) console.log('no hidden files in use')
JS
}

common() {
  local out=$1
  local idx=${PRECINCT_INDEX_DIR:-$root/../precinct-index}
  if [ -f "$idx/bin.js" ]; then
    mkdir -p "$out/index"
    cp "$idx/bin.js" "$idx/package.json" "$idx/LICENSE" "$out/index/"
    cp -R "$idx/lib" "$out/index/lib"
  else
    echo "stage-runtime: precinct-index not found at $idx" >&2
    exit 1
  fi
  cp "$tmp/NODE-LICENSE" "$out/"
}

case $plat in
  linux-amd64|linux-arm64)
    cpu=${plat#linux-}
    [ "$cpu" = amd64 ] && cpu=x64
    out=${ALCOVE_HOST_RUNTIME:-$root/resources/$plat/runtime}
    [ ! -e "$out" ] || { echo "runtime already exists: $out" >&2; exit 1; }
    node_exe "node-v$NODE_VERSION-linux-$cpu.tar.gz" "$out"
    modules linux "$cpu" "$out"
    common "$out"
    ;;
  windows-amd64)
    out=$root/resources/windows-amd64/runtime
    rm -rf "$out"
    node_exe "node-v$NODE_VERSION-win-x64.zip" "$out"
    modules win32 x64 "$out"
    common "$out"
    echo "staged $out ($(du -sh "$out" | cut -f1))"
    ;;
  darwin-arm64|darwin-amd64)
    cpu=${plat#darwin-}
    [ "$cpu" = amd64 ] && cpu=x64
    out=$root/resources/$plat/runtime
    # resources/darwin/runtime is the universal build's shared tree, which
    # mygo would add to the .app of either CPU.
    rm -rf "$out" "$root/resources/darwin/runtime"
    node_exe "node-v$NODE_VERSION-darwin-$cpu.tar.gz" "$out"
    modules darwin "$cpu" "$out"
    common "$out"
    if [ "$(uname -s)" = Darwin ] && command -v swiftc >/dev/null 2>&1 && [ -f "$root/macos-helper/alcove-screen-helper/main.swift" ]; then
      swift_arch=$cpu
      [ "$swift_arch" = x64 ] && swift_arch=x86_64
      swiftc -O -target "${swift_arch}-apple-macos13.0" \
        "$root/macos-helper/alcove-screen-helper/main.swift" \
        -o "$out/alcove-screen-helper"
      chmod +x "$out/alcove-screen-helper"
      swiftc -O -target "${swift_arch}-apple-macos13.0" \
        "$root/macos-helper/alcove-computer-helper/WindowInput.swift" \
        "$root/macos-helper/alcove-computer-helper/main.swift" \
        -o "$out/alcove-computer-helper"
    fi
    echo "staged $out ($(du -sh "$out" | cut -f1))"
    ;;
  *) echo "unsupported platform $plat (darwin-arm64, darwin-amd64, windows-amd64, linux-amd64 or linux-arm64)" >&2; exit 2 ;;
esac
