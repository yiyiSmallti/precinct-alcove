#!/usr/bin/env bash
# Build and sign the seven first-party plugins for runtime/plugins/.
#
#   installer/stage-plugins.sh darwin-arm64 [platform...]
#
# A linux-* platform gets the same plugins with a sidecar for its CPU instead
# of the macOS and Windows ones (installer/build-linux-host.sh).
#
#   ALCOVE_HOST_RUNTIME     where a linux-* platform's runtime is staged
#                           (default resources/<platform>/runtime)
#   DOVETAIL_DIR            precinct-dovetail checkout (default ../precinct-dovetail)
#   RUNTIMES_DIR            precinct-runtimes checkout (default ../precinct-runtimes)
#   PSTACK_DIR              precinct-pstack checkout (default ../precinct-pstack)
#   PRECINCT_SIGNING_KEY    first-party private key (default ~/.precinct/keys/precinct-first-party.key)
#   DOVETAIL_DEFAULT_INDEX  the index the market reads until the user sets one
#   ALCOVE_SIGN             a Developer ID Application identity: the macOS
#                           programs in the plugins are signed with it (with
#                           the hardened runtime and a timestamp) before they
#                           are packed, as notarizing the app requires, and
#                           the packed plugins are checked for any left out
#   ALCOVE_PLUGIN_CACHE     a folder that keeps the packed plugins for the next
#                           build of the same sources. A signature holds the
#                           time it was made, so signing unchanged plugins
#                           again changes nearly all of their tarballs, and
#                           every macOS delta update carried them (45 of 48 MB)
#
#   installer/stage-plugins.sh --cache-keys
#
# prints "<group>=<group>-<key>" for each folder the cache would hold, for the
# release workflow to restore and save them.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd)
dovetail=$(cd "${DOVETAIL_DIR:-$root/../precinct-dovetail}" && pwd)
runtimes=$(cd "${RUNTIMES_DIR:-$root/../precinct-runtimes}" && pwd)
pstack=$(cd "${PSTACK_DIR:-$root/../precinct-pstack}" && pwd)

# cache_name <group> <checkout>...: the cache folder of the plugins built from
# the checkouts: their commits, this script, the tools and the identity. Fails
# for a checkout with changes, whose build is not what its commit says.
cache_name() {
  local group=$1 dir commit
  shift
  {
    for dir in "$@"; do
      commit=$(git -C "$dir" rev-parse HEAD) || return 1
      [ -z "$(git -C "$dir" status --porcelain)" ] || return 1
      echo "$commit"
    done
    git hash-object "$root/installer/stage-plugins.sh" && go version && node --version &&
      printf '%s\n' "$(uname -sm)" "${ALCOVE_SIGN:-}" "${DOVETAIL_DEFAULT_INDEX:-}"
  } > "$tmp/key" || return 1
  echo "$group-$(git hash-object --stdin < "$tmp/key")"
}
# runtimes' go.mod replaces precinct-dovetail with this sibling.
runtimes_dovetail=$runtimes/../precinct-dovetail-runtimes
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Before anything builds, which may write to the checkouts.
dovetail_cache= runtimes_cache=
if [ -n "${ALCOVE_PLUGIN_CACHE:-}" ] || [ "${1:-}" = --cache-keys ]; then
  dovetail_cache=$(cache_name dovetail "$dovetail") || dovetail_cache=
  runtimes_cache=$(cache_name runtimes "$runtimes" "$runtimes_dovetail") || runtimes_cache=
fi
if [ "${1:-}" = --cache-keys ]; then
  [ -n "$dovetail_cache" ] && [ -n "$runtimes_cache" ] \
    || { echo "stage-plugins: a plugin checkout has changes or is not a git checkout" >&2; exit 1; }
  printf 'dovetail=%s\nruntimes=%s\n' "$dovetail_cache" "$runtimes_cache"
  exit 0
fi
key=${PRECINCT_SIGNING_KEY:-$HOME/.precinct/keys/precinct-first-party.key}
[ -f "$key" ] || { echo "stage-plugins: no signing key at $key (set PRECINCT_SIGNING_KEY)" >&2; exit 1; }
mkdir -p "$tmp/out"

# cached <folder> <plugin>...: takes the plugins from the cache, all or none.
cached() {
  local dir=${ALCOVE_PLUGIN_CACHE:-}/$1 plugin tgzs
  [ -n "${ALCOVE_PLUGIN_CACHE:-}" ] && [ -n "$1" ] || return 1
  shift
  for plugin in "$@"; do
    tgzs=("$dir/precinct-$plugin-"*.tgz)
    [ ${#tgzs[@]} -eq 1 ] && tar -tzf "${tgzs[0]}" >/dev/null 2>&1 || return 1
  done
  cp "$dir"/*.tgz "$tmp/out/" || return 1
  echo "stage-plugins: reusing $* as signed before"
}
# keep <folder> <plugin>...: puts the plugins just built into the cache.
keep() {
  local name=$1 plugin
  [ -n "${ALCOVE_PLUGIN_CACHE:-}" ] && [ -n "$name" ] || return 0
  shift
  mkdir -p "$tmp/keep/$name" "$ALCOVE_PLUGIN_CACHE"
  for plugin in "$@"; do cp "$tmp/out/precinct-$plugin-"*.tgz "$tmp/keep/$name/"; done
  rm -rf "${ALCOVE_PLUGIN_CACHE:?}/$name"
  mv "$tmp/keep/$name" "$ALCOVE_PLUGIN_CACHE/$name"
}
(cd "$dovetail" && go build -o "$tmp/dovetail" ./registry/cli)
# Apple's notary service looks inside the plugins' tarballs, so with a
# Developer ID their macOS programs (cloister's sidecar) carry its signature.
devid=
case ${ALCOVE_SIGN:-} in "Developer ID Application:"*) devid=$ALCOVE_SIGN ;; esac
is_macho() { file -b "$1" | grep -q '^Mach-O'; }
sign_macho() {
  [ -n "$devid" ] && [ -d "$1" ] || return 0
  while IFS= read -r -d '' f; do
    if is_macho "$f"; then
      codesign --force --options runtime --timestamp --sign "$devid" "$f"
    fi
  done < <(find "$1" -type f -print0)
}
if ! cached "$dovetail_cache" dovetail daily cloister; then
  for plugin in dovetail daily cloister; do
    "$dovetail/plugins/alcove/$plugin/build.sh"
    sign_macho "$dovetail/plugins/alcove/$plugin/bin"
    "$tmp/dovetail" pack "$dovetail/plugins/alcove/$plugin" -o "$tmp/out" >/dev/null
  done
  keep "$dovetail_cache" dovetail daily cloister
fi
if ! cached "$runtimes_cache" pi codex dsh; then
  "$runtimes/build.sh" "$tmp/out" pi codex dsh
  # Reject stale sibling checkouts. Older Pi builds select the archive directory
  # as the executable, and older Codex builds cannot use the bot memory sandbox.
  node -e '
    for (const [id, minPatch] of [["pi", 2], ["codex", 5]]) {
      const {name, version} = require(process.argv[1] + "/" + id + "/package.json")
      const [release, prerelease] = version.split("+")[0].split("-", 2)
      const [major, minor, patch] = release.split(".").map(Number)
      const fixed = major > 0 || minor > 2 || (minor === 2 &&
        (patch > minPatch || (patch === minPatch && prerelease === undefined)))
      if (name !== "@precinct/" + id || !fixed) {
        throw new Error("stage-plugins: expected @precinct/" + id + " >= 0.2." + minPatch + ", got " + name + "@" + version)
      }
    }
  ' "$tmp/out"
  # runtimes' build packs each provider and leaves its directory next to the
  # tarball: sign the managed runtime there and pack it again.
  if [ -n "$devid" ]; then
    for provider in pi codex dsh; do
      sign_macho "$tmp/out/$provider/bin"
      (cd "$tmp/out/$provider" && npm pack --silent --pack-destination "$tmp/out" >/dev/null)
    done
  fi
  keep "$runtimes_cache" pi codex dsh
fi
# pstack's build checks its skills against the pinned upstream commit, as
# its own release does; a checkout without that upstream fetches it.
if [ ! -d "$pstack/.upstream/.git" ]; then
  repo=$(node -p 'require(process.argv[1]).repository' "$pstack/upstream.json")
  commit=$(node -p 'require(process.argv[1]).commit' "$pstack/upstream.json")
  git init -q "$pstack/.upstream"
  git -C "$pstack/.upstream" fetch -q --depth 1 "$repo" "$commit"
  git -C "$pstack/.upstream" checkout -q --detach FETCH_HEAD
fi
"$pstack/build.sh" "$tmp/out" >/dev/null
for tgz in "$tmp"/out/*.tgz; do
  "$tmp/dovetail" sign "$tgz" -key "$key" >/dev/null
done

if [ -n "$devid" ]; then
  for tgz in "$tmp"/out/*.tgz; do
    x=$tmp/check/$(basename "$tgz" .tgz)
    mkdir -p "$x" && tar -xzf "$tgz" -C "$x"
    while IFS= read -r -d '' f; do
      # Not piped into grep -q: under pipefail its early exit fails codesign.
      if is_macho "$f" && [[ $'\n'$(codesign -dvv "$f" 2>&1)$'\n' != *$'\n'"Authority=$devid"$'\n'* ]]; then
        echo "stage-plugins: ${f#"$x"/} in $(basename "$tgz") is not signed with $devid; notarization would reject it" >&2
        exit 1
      fi
    done < <(find "$x" -type f -print0)
  done
fi

for p in "$@"; do
  case $p in
    linux-*)
      dest=${ALCOVE_HOST_RUNTIME:-resources/$p/runtime}/plugins
      rm -rf "$dest"
      DOVETAIL_DIR=$dovetail RUNTIMES_DIR=$runtimes installer/linux-plugins.sh "${p#linux-}" "$tmp/out" "$dest"
      for tgz in "$dest"/*.tgz; do
        "$tmp/dovetail" sign "$tgz" -key "$key" >/dev/null
      done
      continue ;;
  esac
  dest=resources/$p/runtime/plugins
  rm -rf "$dest" && mkdir -p "$dest"
  cp "$tmp"/out/*.tgz "$tmp"/out/*.tgz.sig "$dest/"
done
