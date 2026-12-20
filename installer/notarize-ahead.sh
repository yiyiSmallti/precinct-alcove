#!/usr/bin/env bash
# Notarizes the macOS apps and makes their disk images while mygo build is
# still making the delta updates, which takes about as long:
#
#   installer/notarize-ahead.sh <dir> darwin-arm64 darwin-amd64 &
#   go tool mygo build …
#
# mygo prepares build/<platform> in build/.staging-<platform>-*, and writes
# the update archive there once the app is signed: from then on the app no
# longer changes. This copies it to <dir>/<platform>, notarizes and staples
# the copy and makes the notarized image of it there. mygo's own app stays
# as it is, for the archive and the deltas hold it without the ticket.
# build.sh creates <dir> before mygo starts, and takes the results after.
set -euo pipefail
cd "$(dirname "$0")/.."
dir=${1:?usage: installer/notarize-ahead.sh <dir> <platform>...}
shift

# copy_app copies the signed app of a platform to $dir/<platform>, if it is
# there yet: in the staging directory, or in build/<platform>, where mygo
# moves it at the end (maybe in the middle of a copy, which then fails).
# Either must be of this build, so newer than $dir/started.
copy_app() {
  local plat=$1 from app
  for from in $(find build -maxdepth 1 -name ".staging-$plat-*" -newer "$dir/started") "build/$plat"; do
    if [ "$from" = "build/$plat" ]; then
      [ "$from" -nt "$dir/started" ] || continue
    else
      [ -n "$(find "$from" -maxdepth 1 -name "*-$plat.tar.gz" 2>/dev/null)" ] || continue
    fi
    app=$(find "$from" -maxdepth 1 -name '*.app' -print -quit 2>/dev/null) || continue
    [ -n "$app" ] || continue
    rm -rf "${dir:?}/$plat"
    mkdir -p "$dir/$plat"
    if ditto "$app" "$dir/$plat/$(basename "$app")" 2>/dev/null &&
      codesign --verify --strict --deep "$dir/$plat/$(basename "$app")" 2>/dev/null; then
      return 0
    fi
  done
  return 1
}

for plat in "$@"; do
  until copy_app "$plat"; do
    # build.sh removes $dir when the build failed.
    [ -e "$dir/started" ] || exit 1
    sleep 1
  done
  app=$(find "$dir/$plat" -maxdepth 1 -name '*.app' -print -quit)
  installer/notarize.sh "$app"
  ALCOVE_NOTARIZE=1 installer/dmg/make.sh "$app" "$dir/$plat/$(installer/dmg/name.sh "$plat")"
  echo "notarize-ahead: $plat is ready"
done
