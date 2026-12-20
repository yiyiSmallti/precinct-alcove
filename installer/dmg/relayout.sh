#!/usr/bin/env bash
# Makes the disk image of each macOS build with Alcove's own window:
# background.tiff behind the icons, laid out by settings.py. mygo's images
# have a plain white window and no option for a background, so build.sh runs
# mygo with -skip-dmg and then this:
#
#   installer/dmg/relayout.sh darwin-arm64 darwin-amd64
#
# For each platform it takes the signed app mygo left in build/<platform>,
# makes <slug>-<version>-<arch>.dmg next to it (the name mygo gives its
# images; make.sh signs and notarizes it), and adds its SHA-256 to
# build/SHA256SUMS. The app, its signature and the update files are
# untouched. With ALCOVE_DMG_DIR, the image is already made, in
# $ALCOVE_DMG_DIR/<platform> (installer/notarize-ahead.sh), and moves here.
set -euo pipefail
cd "$(dirname "$0")/../.."

sums=build/SHA256SUMS
for plat in "$@"; do
  case $plat in darwin-*) ;; *) echo "relayout: $plat is not a macOS platform" >&2; exit 1 ;; esac
  name=$(installer/dmg/name.sh "$plat")
  dmg=build/$plat/$name
  if [ -n "${ALCOVE_DMG_DIR:-}" ]; then
    mv -f "$ALCOVE_DMG_DIR/$plat/$name" "$dmg"
  else
    app=$(find "build/$plat" -maxdepth 1 -name '*.app' -print -quit)
    [ -n "$app" ] || { echo "relayout: no app in build/$plat" >&2; exit 1; }
    installer/dmg/make.sh "$app" "$dmg"
  fi

  # SHA256SUMS lists the files to publish, sorted by name as mygo writes it.
  # Stapling changed the image, so its checksum comes last.
  if [ -f "$sums" ]; then
    sum=$(shasum -a 256 "$dmg" | awk '{print $1}')
    { awk -v n="$name" '$2 != n' "$sums"; printf '%s  %s\n' "$sum" "$name"; } | sort -k2 > "$sums.tmp"
    mv "$sums.tmp" "$sums"
  fi
done
