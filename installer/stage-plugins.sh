#!/usr/bin/env bash
# Build and sign the seven first-party plugins for runtime/plugins/.
#
#   installer/stage-plugins.sh darwin-arm64 [platform...]
#
#   DOVETAIL_DIR            precinct-dovetail checkout (default ../precinct-dovetail)
#   RUNTIMES_DIR            precinct-runtimes checkout (default ../precinct-runtimes)
#   PSTACK_DIR              precinct-pstack checkout (default ../precinct-pstack)
#   PRECINCT_SIGNING_KEY    first-party private key (default ~/.precinct/keys/precinct-first-party.key)
#   DOVETAIL_DEFAULT_INDEX  the index the market reads until the user sets one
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
(cd "$dovetail" && go build -o "$tmp/dovetail" ./registry/cli)
for plugin in dovetail daily cloister; do
  "$dovetail/plugins/alcove/$plugin/build.sh"
  "$tmp/dovetail" pack "$dovetail/plugins/alcove/$plugin" -o "$tmp/out" >/dev/null
done
"$runtimes/build.sh" "$tmp/out" pi codex dsh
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

for p in "$@"; do
  dest=resources/$p/runtime/plugins
  rm -rf "$dest" && mkdir -p "$dest"
  cp "$tmp"/out/*.tgz "$tmp"/out/*.tgz.sig "$dest/"
done
