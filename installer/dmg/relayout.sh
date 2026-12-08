#!/usr/bin/env bash
# Rebuilds the disk images mygo made with Alcove's own window: background.tiff
# behind the icons, laid out by settings.py. mygo's images have a plain white
# window and no option for a background, so build.sh runs this right after
# `mygo build`:
#
#   installer/dmg/relayout.sh build/darwin-arm64/alcove-0.1.13-arm64.dmg ...
#
# For each image it copies the signed app out unchanged (ditto), builds the
# new image with dmgbuild, signs it like mygo does when ALCOVE_SIGN is set,
# and puts its SHA-256 in build/SHA256SUMS in place of the old one. The app,
# its signature and the update files are untouched.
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

sums=build/SHA256SUMS
for dmg in "$@"; do
  [ -f "$dmg" ] || { echo "relayout: no $dmg" >&2; exit 1; }
  name=$(basename "$dmg")
  echo "relayout: $name"
  work=$(mktemp -d "${TMPDIR:-/tmp}/alcove-dmg.XXXXXX")
  mnt="$work/mnt"
  mkdir "$mnt"
  hdiutil attach -readonly -noverify -noautoopen -nobrowse -mountpoint "$mnt" "$dmg" >/dev/null
  app=$(find "$mnt" -maxdepth 1 -name '*.app' -print -quit)
  [ -n "$app" ] || { hdiutil detach -force "$mnt" >/dev/null; echo "relayout: no app in $name" >&2; exit 1; }
  ditto --noclone "$app" "$work/$(basename "$app")"
  hdiutil detach "$mnt" >/dev/null
  app="$work/$(basename "$app")"
  codesign --verify --strict --deep "$app"

  volume=$(basename "$app" .app)
  "$venv/bin/dmgbuild" -s installer/dmg/settings.py -D app="$app" -D background="$PWD/installer/dmg/background.tiff" "$volume" "$work/$name" >/dev/null
  if [ -n "${ALCOVE_SIGN:-}" ]; then
    codesign --force --timestamp --sign "$ALCOVE_SIGN" "$work/$name"
  fi
  mv -f "$work/$name" "$dmg"
  rm -rf "$work"

  if [ -f "$sums" ] && grep -q "  $name\$" "$sums"; then
    sum=$(shasum -a 256 "$dmg" | awk '{print $1}')
    awk -v n="$name" -v s="$sum" '{ if ($2 == n) print s "  " n; else print }' "$sums" > "$sums.tmp"
    mv "$sums.tmp" "$sums"
  fi
done
