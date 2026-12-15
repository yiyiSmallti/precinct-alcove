#!/usr/bin/env bash
set -euo pipefail
dest=$1
mkdir -p "$dest"
cp -R assets/. "$dest/"
cp node_modules/@xterm/xterm/lib/xterm.js node_modules/@xterm/xterm/css/xterm.css \
   node_modules/marked/marked.min.js node_modules/dompurify/dist/purify.min.js \
   node_modules/chart.js/dist/chart.umd.min.js node_modules/mermaid/dist/mermaid.min.js "$dest/"
for lib in @xterm/xterm marked dompurify chart.js mermaid; do
    echo "$lib"
    cat node_modules/"$lib"/LICENSE*
    echo
done >> "$dest/THIRD_PARTY_NOTICES.txt"
cp ../../internal/openui/OpenUI/{index.html,runtime.gz,LICENSE,prompt.txt} "$dest/"

# Brand portraits are shared with the iOS client.
icons=../ios/AlcoveMobile/Assets.xcassets
mkdir -p "$dest/agents"
cp "$icons"/index-avatar.imageset/*.png "$dest/agents/index.png"
for icon in "$icons"/agent-*.imageset/*.png; do
    name=${icon##*/}
    cp "$icon" "$dest/agents/${name#agent-}"
done
