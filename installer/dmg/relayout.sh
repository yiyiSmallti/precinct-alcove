#!/usr/bin/env bash
# Makes the disk image of each macOS build with Alcove's own window:
# background.tiff behind the icons, laid out by settings.py. mygo's images
# have a plain white window and no option for a background, so build.sh runs
# mygo with -skip-dmg and then this:
#
#   installer/dmg/relayout.sh darwin-arm64 darwin-amd64
#
# For each platform it takes the signed app mygo left in build/<platform>,
# builds <slug>-<version>-<arch>.dmg next to it with dmgbuild (the name mygo
# gives its images), signs it like mygo does when ALCOVE_SIGN is set,
# notarizes and staples it when ALCOVE_NOTARIZE=1 (installer/notarize.sh),
# and adds its SHA-256 to build/SHA256SUMS. The app, its signature and the update
# files are untouched.
#
# dmgbuild (pinned below) is installed into a virtualenv under
# ${ALCOVE_DMGBUILD_VENV:-$HOME/.cache/alcove-dmgbuild}.
set -euo pipefail
cd "$(dirname "$0")/../.."

DMGBUILD_VERSION=1.6.5
venv=${ALCOVE_DMGBUILD_VENV:-$HOME/.cache/alcove-dmgbuild}
if [ ! -x "$venv/bin/dmgbuild" ] || [ "$("$venv/bin/python" -c 'import importlib.metadata as m; print(m.version("dmgbuild"))' 2>/dev/null)" != "$DMGBUILD_VERSION" ]; then
  python3 -m venv "$venv"
  "$venv/bin/pip" install --quiet --disable-pip-version-check "dmgbuild==$DMGBUILD_VERSION"
fi

read -r slug version < <(python3 -c 'import json; c = json.load(open("mygo.json")); print(c.get("slug") or c["name"].lower(), c["version"])')
sums=build/SHA256SUMS
for plat in "$@"; do
  case $plat in darwin-*) ;; *) echo "relayout: $plat is not a macOS platform" >&2; exit 1 ;; esac
  app=$(find "build/$plat" -maxdepth 1 -name '*.app' -print -quit)
  [ -n "$app" ] || { echo "relayout: no app in build/$plat" >&2; exit 1; }
  codesign --verify --strict --deep "$app"
  name=$slug-$version-${plat#darwin-}.dmg
  dmg=build/$plat/$name
  echo "relayout: $name"
  "$venv/bin/dmgbuild" -s installer/dmg/settings.py -D app="$PWD/$app" -D background="$PWD/installer/dmg/background.tiff" \
    "$(basename "$app" .app)" "$dmg" >/dev/null
  if [ -n "${ALCOVE_SIGN:-}" ]; then
    codesign --force --timestamp --sign "$ALCOVE_SIGN" "$dmg"
  fi
  # Stapling changes the image, so it comes before the checksum.
  if [ "${ALCOVE_NOTARIZE:-0}" = 1 ]; then
    installer/notarize.sh "$dmg"
  fi

  # SHA256SUMS lists the files to publish, sorted by name as mygo writes it.
  if [ -f "$sums" ]; then
    sum=$(shasum -a 256 "$dmg" | awk '{print $1}')
    { awk -v n="$name" '$2 != n' "$sums"; printf '%s  %s\n' "$sum" "$name"; } | sort -k2 > "$sums.tmp"
    mv "$sums.tmp" "$sums"
  fi
done
