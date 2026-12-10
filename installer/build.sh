#!/usr/bin/env bash
# Builds Alcove's installers: stages the runtime of each platform, then
# mygo build. Run on macOS (the .app, its signing and the .dmg need it; the
# Windows installer needs NSIS: brew install makensis).
#
#   installer/build.sh                       # darwin-arm64 darwin-amd64 windows-amd64
#   installer/build.sh darwin-arm64          # one platform
#   ALCOVE_RESTAGE=0 installer/build.sh      # keep runtimes already staged
#   ALCOVE_MARKET=0 installer/build.sh       # keep the staged plugins
#   ALCOVE_SIGN="Apple Development: …" installer/build.sh
#                                            # sign with a fixed identity, not ad hoc
#   ALCOVE_UPLOAD=1 installer/build.sh darwin-arm64 darwin-amd64
#                                            # also upload to a draft release of
#                                            # yiyiSmallti/precinct-alcove (publish it
#                                            # to ship the update)
#
# Updates are signed with the key of `go tool mygo keygen`: the
# MYGO_UPDATER_PRIVATE_KEY environment variable, else the key file keygen
# wrote on this Mac. Without either the build makes no update files, and an
# upload stops before building.
#
# An ad hoc signature names the app by its hash, so every build is a new
# app to the Keychain and asks for the login password again; signed with a
# certificate, rebuilds keep the access the user granted.
#
# Signing, notarization and update signing are configured in mygo.json and
# the environment (see README.dev.md, 打包).
set -euo pipefail
cd "$(dirname "$0")/.."

plats=("$@")
[ ${#plats[@]} -eq 0 ] && plats=(darwin-arm64 darwin-amd64 windows-amd64)

targets=()
for p in "${plats[@]}"; do
  staged=resources/$p/runtime
  if [ "${ALCOVE_RESTAGE:-1}" != 0 ] || [ ! -d "$staged" ]; then
    installer/stage-runtime.sh "$p"
  fi
  targets+=("${p/-//}")
done
if [ "${ALCOVE_MARKET:-1}" != 0 ]; then
  installer/stage-plugins.sh "${plats[@]}"
fi
sign=()
[ -n "${ALCOVE_SIGN:-}" ] && sign=(-sign "$ALCOVE_SIGN")
key="$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ] && [ -f "$key" ]; then
  MYGO_UPDATER_PRIVATE_KEY=$(cat "$key")
  export MYGO_UPDATER_PRIVATE_KEY
fi
upload=()
if [ "${ALCOVE_UPLOAD:-0}" != 0 ]; then
  # mygo uploads during the build, so reject stale runtime files before it starts.
  installer/check-no-dsh.sh
  upload=(-upload)
  # mygo finds the newest published release through the GitHub API.
  if [ -z "${GH_TOKEN:-}" ]; then GH_TOKEN=$(gh auth token); export GH_TOKEN; fi
fi
# mygo's disk images have a plain white window, so without -upload mygo
# makes none and installer/dmg makes them over Alcove's background. -upload
# publishes during the build, so those keep mygo's image and window.
skipdmg=()
macs=()
for p in "${plats[@]}"; do
  case $p in darwin-*) macs+=("$p") ;; esac
done
[ ${#upload[@]} -eq 0 ] && [ ${#macs[@]} -gt 0 ] && skipdmg=(-skip-dmg)
if [ -n "${ALCOVE_GOOGLE_CLIENT_SECRET:-}" ]; then
  export GOFLAGS="${GOFLAGS:+$GOFLAGS }-ldflags=-X=github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth.DefaultGoogleClientSecret=${ALCOVE_GOOGLE_CLIENT_SECRET}"
fi
go tool mygo build -platform "$(IFS=,; echo "${targets[*]}")" ${sign[@]+"${sign[@]}"} ${upload[@]+"${upload[@]}"} ${skipdmg[@]+"${skipdmg[@]}"}
[ ${#skipdmg[@]} -eq 0 ] || installer/dmg/relayout.sh "${macs[@]}"
installer/check-no-dsh.sh
