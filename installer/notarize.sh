#!/usr/bin/env bash
# Notarizes a signed .app or .dmg with Apple and staples the ticket to it,
# so that Gatekeeper opens it on any Mac, even offline:
#
#   installer/notarize.sh build/darwin-arm64/Alcove.app
#
# The app or image must be signed with a Developer ID Application identity
# and, for an app, with the hardened runtime (mygo signs it so). The
# credentials are either a profile of `xcrun notarytool store-credentials`
# in the login keychain:
#
#   ALCOVE_NOTARY_PROFILE     the profile's name
#
# or an Apple ID of the team with an app-specific password, as in CI:
#
#   ALCOVE_NOTARY_APPLE_ID    the Apple ID
#   ALCOVE_NOTARY_PASSWORD    its app-specific password (account.apple.com)
#   ALCOVE_NOTARY_TEAM_ID     the team of the signing identity
#
# Apple usually answers in minutes; a team's first submission can take far
# longer, so this waits up to ALCOVE_NOTARY_TIMEOUT (default 60m).
set -euo pipefail

path=${1:?usage: installer/notarize.sh <app or dmg>}
[ -e "$path" ] || { echo "notarize: no $path" >&2; exit 1; }

if [ -n "${ALCOVE_NOTARY_PROFILE:-}" ]; then
  auth=(--keychain-profile "$ALCOVE_NOTARY_PROFILE")
elif [ -n "${ALCOVE_NOTARY_APPLE_ID:-}" ]; then
  : "${ALCOVE_NOTARY_PASSWORD:?notarize: set ALCOVE_NOTARY_PASSWORD}"
  : "${ALCOVE_NOTARY_TEAM_ID:?notarize: set ALCOVE_NOTARY_TEAM_ID}"
  auth=(--apple-id "$ALCOVE_NOTARY_APPLE_ID" --password "$ALCOVE_NOTARY_PASSWORD" --team-id "$ALCOVE_NOTARY_TEAM_ID")
else
  echo "notarize: set ALCOVE_NOTARY_PROFILE, or ALCOVE_NOTARY_APPLE_ID with its password and team" >&2
  exit 1
fi

# notarytool takes a .dmg, .pkg or .zip; an app goes up as a zip of it.
submit=$path tmp=
case $path in
  *.app)
    tmp=$(mktemp -d)
    submit=$tmp/$(basename "$path" .app).zip
    ditto -c -k --keepParent "$path" "$submit"
    ;;
esac
cleanup() { if [ -n "$tmp" ]; then rm -rf "$tmp"; fi; }
trap cleanup EXIT

echo "notarize: $(basename "$path")"
out=$(xcrun notarytool submit "$submit" "${auth[@]}" --wait --timeout "${ALCOVE_NOTARY_TIMEOUT:-60m}" --output-format json)
id=$(printf '%s' "$out" | python3 -c 'import json, sys; print(json.load(sys.stdin).get("id", ""))')
status=$(printf '%s' "$out" | python3 -c 'import json, sys; print(json.load(sys.stdin).get("status", ""))')
if [ "$status" != Accepted ]; then
  echo "notarize: $(basename "$path") was not accepted ($status, submission $id)" >&2
  # Apple's log names each file it rejected and why.
  [ -z "$id" ] || xcrun notarytool log "$id" "${auth[@]}" >&2 || true
  exit 1
fi
xcrun stapler staple -q "$path"
xcrun stapler validate -q "$path"
