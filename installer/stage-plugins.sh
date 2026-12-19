#!/usr/bin/env bash
# Build and sign the seven first-party plugins for runtime/plugins/.
#
#   installer/stage-plugins.sh darwin-arm64 [platform...]
#
# A linux-* platform gets the same plugins with a sidecar for its CPU instead
# of the macOS and Windows ones (installer/build-linux-host.sh). The others get
# them with the sidecar of their system only, and not compressed, which keeps
# the delta updates small (tools/pluginpack).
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
#   ALCOVE_PLUGIN_CACHE     a folder that keeps the plugins packed with signed
#                           programs, for the next build to ship again when
#                           they come out the same. A signature holds the time
#                           it was made, so signing an unchanged plugin again
#                           changes most of its tarball, and the macOS delta
#                           updates carried them all (45 of 48 MB). Only what
#                           this build used stays in the folder
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd)
dovetail=$(cd "${DOVETAIL_DIR:-$root/../precinct-dovetail}" && pwd)
runtimes=$(cd "${RUNTIMES_DIR:-$root/../precinct-runtimes}" && pwd)
pstack=$(cd "${PSTACK_DIR:-$root/../precinct-pstack}" && pwd)
key=${PRECINCT_SIGNING_KEY:-$HOME/.precinct/keys/precinct-first-party.key}
[ -f "$key" ] || { echo "stage-plugins: no signing key at $key (set PRECINCT_SIGNING_KEY)" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# The commit stamped into a program would change it with every commit.
export GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false"
mkdir -p "$tmp/out" "$tmp/signed"
(cd "$dovetail" && go build -o "$tmp/dovetail" ./registry/cli)
go build -o "$tmp/pluginpack" ./tools/pluginpack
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
# tree_key <folder>: names the content of a plugin, its unsigned programs
# included, together with how it is signed.
tree_key() {
  (
    cd "$1"
    git hash-object "$root/installer/stage-plugins.sh"
    printf '%s\n' "$devid"
    find . -type f -perm -100 | LC_ALL=C sort
    find . -type f -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256
  ) | shasum -a 256 | cut -c1-40
}
# same_plugin <tgz> <folder>: whether the signed package holds the plugin in
# the folder: the same files, but for the programs, which are ours by their
# signature. The cache is not trusted further than that.
same_plugin() {
  local x=$tmp/cached f
  rm -rf "$x" && mkdir "$x" && tar -xzf "$1" -C "$x" 2>/dev/null || return 1
  [ "$(cd "$x" && find . | LC_ALL=C sort)" = "$(cd "$2" && find . | LC_ALL=C sort)" ] || return 1
  while IFS= read -r -d '' f; do
    if is_macho "$2/$f"; then
      codesign --verify --strict "$x/$f" 2>/dev/null || return 1
      [[ $'\n'$(codesign -dvv "$x/$f" 2>&1)$'\n' == *$'\n'"Authority=$devid"$'\n'* ]] || return 1
    else
      cmp -s "$x/$f" "$2/$f" || return 1
    fi
  done < <(cd "$2" && find . -type f -print0)
}
# sign_plugin <plugin> <folder> <pack command>...: replaces the plugin's
# package in out/ by one with signed programs: the one of an earlier build if
# the plugin is the same, else signs those in the folder's bin/ and packs it
# again.
sign_plugin() {
  local plugin=$1 dir=$2 tgz x name cached
  shift 2
  [ -n "$devid" ] || return 0
  tgz=$(echo "$tmp/out/precinct-$plugin-"*.tgz)
  x=$tmp/unsigned/$plugin
  mkdir -p "$x" && tar -xzf "$tgz" -C "$x"
  name=$plugin-$(tree_key "$x").tgz
  cached=${ALCOVE_PLUGIN_CACHE:-}/$name
  if [ -n "${ALCOVE_PLUGIN_CACHE:-}" ] && [ -f "$cached" ] && same_plugin "$cached" "$x"; then
    echo "stage-plugins: $plugin is unchanged, shipping the package signed before"
    cp "$cached" "$tgz"
  else
    echo "stage-plugins: signing $plugin"
    sign_macho "$dir/bin"
    "$@" >/dev/null
  fi
  cp "$tgz" "$tmp/signed/$name"
}
for plugin in dovetail daily cloister; do
  pack=("$tmp/dovetail" pack "$dovetail/plugins/alcove/$plugin" -o "$tmp/out")
  "$dovetail/plugins/alcove/$plugin/build.sh"
  "${pack[@]}" >/dev/null
  sign_plugin "$plugin" "$dovetail/plugins/alcove/$plugin" "${pack[@]}"
done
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
repack() { (cd "$tmp/out/$1" && npm pack --silent --pack-destination "$tmp/out"); }
for provider in pi codex dsh; do
  sign_plugin "$provider" "$tmp/out/$provider" repack "$provider"
done
if [ -n "$devid" ] && [ -n "${ALCOVE_PLUGIN_CACHE:-}" ]; then
  mkdir -p "$ALCOVE_PLUGIN_CACHE"
  rm -f "$ALCOVE_PLUGIN_CACHE"/*.tgz
  cp "$tmp"/signed/*.tgz "$ALCOVE_PLUGIN_CACHE/"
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
  for tgz in "$tmp"/out/*.tgz; do
    out=$dest/$(basename "$tgz")
    "$tmp/pluginpack" "$tgz" "${p%%-*}" "$out"
    "$tmp/dovetail" sign "$out" -key "$key" >/dev/null
  done
done
