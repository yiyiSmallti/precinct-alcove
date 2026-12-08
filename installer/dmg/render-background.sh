#!/usr/bin/env bash
# Renders background.html into background.tiff, the 1x and 2x images in one
# file as Finder wants for Retina screens. Needs Google Chrome and the site's
# fonts (cd site && npm ci). Run it after editing background.html and commit
# the tiff; the release build only reads the tiff.
set -euo pipefail
cd "$(dirname "$0")"
chrome="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for scale in 1 2; do
  "$chrome" --headless=new --disable-gpu --hide-scrollbars --allow-file-access-from-files \
    --force-device-scale-factor="$scale" --window-size=660,400 \
    --virtual-time-budget=3000 \
    --screenshot="$work/bg@${scale}x.png" "file://$PWD/background.html" >/dev/null 2>&1
done
sips -s dpiWidth 72 -s dpiHeight 72 "$work/bg@1x.png" >/dev/null
sips -s dpiWidth 144 -s dpiHeight 144 "$work/bg@2x.png" >/dev/null
tiffutil -cathidpicheck "$work/bg@1x.png" "$work/bg@2x.png" -out background.tiff >/dev/null
echo "wrote $(pwd)/background.tiff"
