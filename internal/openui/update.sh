#!/bin/sh
# Refresh the single offline distribution used by both clients.
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
archive=$(npm pack --silent --ignore-scripts --pack-destination "$tmp" @openuidev/browser-bundle@0.2.4)
echo "313c3714f16703251c2c99f50a49acba6c3da32e8428af0c18972c72af3c8027  $tmp/$archive" | shasum -a 256 -c -
tar -xzf "$tmp/$archive" -C "$tmp"
cp "$tmp/package/LICENSE" OpenUI/LICENSE
node pack.cjs "$tmp/package/dist"
