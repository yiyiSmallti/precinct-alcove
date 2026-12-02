#!/usr/bin/env bash
# Mirrors a published release of yiyiSmallti/precinct-alcove to the old
# update repository, yiyiSmallti/alcove-releases, during the move.
#
# Alcove 0.1.1–0.1.5 check yiyiSmallti/alcove-releases for updates; from
# 0.1.6 mygo.json points updates at this repository. The manifests a build
# writes link the archives of this repository, so the copy of update-*.json
# on the old repository moves an old app to the new version, downloaded from
# here, and from then on it checks here. Run it after publishing the release
# here: until then its files cannot be downloaded, and the old apps would
# see an update they cannot fetch.
#
#   installer/mirror-legacy.sh 0.1.6
#
# Stop mirroring once few installs are left on 0.1.5 or older.
set -euo pipefail

version=${1:?usage: installer/mirror-legacy.sh <version>}
from=yiyiSmallti/precinct-alcove
to=yiyiSmallti/alcove-releases
tag=v$version

if [ "$(gh release view "$tag" --repo "$from" --json isDraft --jq .isDraft)" != false ]; then
  echo "publish $tag of $from first: gh release edit $tag --repo $from --draft=false" >&2
  exit 1
fi

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
gh release download "$tag" --repo "$from" --dir "$dir"
notes=$(gh release view "$tag" --repo "$from" --json body --jq .body)

if ! gh release view "$tag" --repo "$to" >/dev/null 2>&1; then
  gh release create "$tag" --repo "$to" --draft --title "$tag" --notes "$notes"
fi
# The manifests go last, so that they never point at a file that is not
# there (as mygo uploads them).
files=() manifests=()
for f in "$dir"/*; do
  case $(basename "$f") in
    update-*.json) manifests+=("$f") ;;
    *) files+=("$f") ;;
  esac
done
gh release upload "$tag" --repo "$to" --clobber "${files[@]}"
gh release upload "$tag" --repo "$to" --clobber "${manifests[@]}"
gh release edit "$tag" --repo "$to" --draft=false
echo "mirrored $tag of $from to $to"
