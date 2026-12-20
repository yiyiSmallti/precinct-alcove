#!/usr/bin/env bash
# Makes one disk image of a signed app with Alcove's own window:
#
#   installer/dmg/make.sh build/darwin-arm64/Alcove.app out/alcove-0.1.0-arm64.dmg
#   installer/dmg/make.sh                    # only install dmgbuild
#
# It signs the image like mygo does when ALCOVE_SIGN is set, and notarizes
# and staples it when ALCOVE_NOTARIZE=1 (installer/notarize.sh). The app is
# untouched.
#
# dmgbuild (pinned below) is installed into a virtualenv under
# ${ALCOVE_DMGBUILD_VENV:-$HOME/.cache/alcove-dmgbuild}.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)

DMGBUILD_VERSION=1.6.5
venv=${ALCOVE_DMGBUILD_VENV:-$HOME/.cache/alcove-dmgbuild}
if [ ! -x "$venv/bin/dmgbuild" ] || [ "$("$venv/bin/python" -c 'import importlib.metadata as m; print(m.version("dmgbuild"))' 2>/dev/null)" != "$DMGBUILD_VERSION" ]; then
  python3 -m venv "$venv"
  "$venv/bin/pip" install --quiet --disable-pip-version-check "dmgbuild==$DMGBUILD_VERSION"
fi
[ $# -gt 0 ] || exit 0

app=$(cd "$1" && pwd) dmg=$2
codesign --verify --strict --deep "$app"
echo "dmg: $(basename "$dmg")"
"$venv/bin/dmgbuild" -s "$here/settings.py" -D app="$app" -D background="$here/background.tiff" \
  "$(basename "$app" .app)" "$dmg" >/dev/null
if [ -n "${ALCOVE_SIGN:-}" ]; then
  codesign --force --timestamp --sign "$ALCOVE_SIGN" "$dmg"
fi
if [ "${ALCOVE_NOTARIZE:-0}" = 1 ]; then
  "$here/../notarize.sh" "$dmg"
fi
