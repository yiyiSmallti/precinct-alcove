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
#   ALCOVE_SIGN="Developer ID Application: …" ALCOVE_NOTARY_PROFILE=alcove-notary \
#     installer/build.sh darwin-arm64        # also notarize the app and the .dmg
#                                            # (installer/notarize.sh), so that
#                                            # Gatekeeper opens them on any Mac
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

notarize=0
if [ -n "${ALCOVE_NOTARY_PROFILE:-}${ALCOVE_NOTARY_APPLE_ID:-}" ]; then
  case ${ALCOVE_SIGN:-} in
    "Developer ID Application:"*) notarize=1 ;;
    *) echo "build: notarizing needs ALCOVE_SIGN to be a Developer ID Application identity" >&2; exit 1 ;;
  esac
fi
if [ "${ALCOVE_UPLOAD:-0}" != 0 ] && [ "$notarize" = 1 ]; then
  # mygo makes and uploads the .dmg itself, before it could be notarized.
  echo "build: ALCOVE_UPLOAD=1 cannot notarize; release through CI" >&2; exit 1
fi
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
# Google's desktop OAuth clients need the client secret at the token
# exchange. mygo passes its own -ldflags to go build, which overrides any in
# GOFLAGS, so it goes in through MYGO_LDFLAGS, which mygo appends to its own.
if [ -n "${ALCOVE_GOOGLE_CLIENT_SECRET:-}" ]; then
  export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth.DefaultGoogleClientSecret=${ALCOVE_GOOGLE_CLIENT_SECRET}"
fi
# Notarizing takes minutes, and so do the delta updates mygo makes after
# signing the app, so the two run side by side (notarize-ahead.sh).
ahead= ahead_pid=
cleanup() {
  [ -n "$ahead" ] || return 0
  rm -rf "$ahead"
  if [ -n "$ahead_pid" ]; then
    kill -- "-$ahead_pid" 2>/dev/null || true
  fi
}
trap cleanup EXIT
if [ "$notarize" = 1 ] && [ ${#macs[@]} -gt 0 ]; then
  installer/dmg/make.sh # installs dmgbuild
  mkdir -p build
  ahead=$(mktemp -d "$PWD/build/.notarized-XXXXXX")
  touch "$ahead/started"
  set -m # a process group of its own, which cleanup ends as a whole
  installer/notarize-ahead.sh "$ahead" "${macs[@]}" &
  ahead_pid=$!
  set +m
fi
go tool mygo build -platform "$(IFS=,; echo "${targets[*]}")" ${sign[@]+"${sign[@]}"} ${upload[@]+"${upload[@]}"} ${skipdmg[@]+"${skipdmg[@]}"}
# A build that dropped the secret signs nobody in with Google (HTTP 400 at
# the token exchange), so check the Mac apps carry it.
if [ -n "${ALCOVE_GOOGLE_CLIENT_SECRET:-}" ]; then
  for p in ${macs[@]+"${macs[@]}"}; do
    app=$(find "build/$p" -maxdepth 1 -name '*.app' -print -quit)
    if ! grep -a -q -F -r -- "$ALCOVE_GOOGLE_CLIENT_SECRET" "$app/Contents/MacOS"; then
      echo "build.sh: $app lacks the Google client secret" >&2
      exit 1
    fi
  done
fi
# The app is notarized and stapled before its .dmg is made, and the .dmg
# after, so both open offline. The update archives mygo made hold the same
# signed app, which Apple already knows by its hash.
if [ -n "$ahead" ]; then
  wait "$ahead_pid" || { ahead_pid=; echo "build: notarizing failed" >&2; exit 1; }
  ahead_pid=
  cdhash() { codesign -dvvv "$1" 2>&1 | sed -n 's/^CDHash=//p'; }
  for p in "${macs[@]}"; do
    app=$(find "build/$p" -maxdepth 1 -name '*.app' -print -quit)
    stapled=$ahead/$p/$(basename "$app")
    hash=$(cdhash "$app")
    if [ -z "$hash" ] || [ "$hash" != "$(cdhash "$stapled")" ]; then
      echo "build: the notarized app is not the one in build/$p" >&2; exit 1
    fi
    rm -rf "$app"
    mv "$stapled" "$app"
  done
  export ALCOVE_DMG_DIR=$ahead
fi
[ ${#skipdmg[@]} -eq 0 ] || installer/dmg/relayout.sh "${macs[@]}"
installer/check-no-dsh.sh
