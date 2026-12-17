#!/usr/bin/env bash
# sibling-ref.sh <output name> <owner/repo> [ssh key]
# Picks which ref of a sibling repository CI checks out: the branch named like
# this pull request's head when the sibling has one, else the branch named
# like its base (a PR stacked on another tests with that PR's siblings), else
# main. Writes <output name>=<ref> to $GITHUB_OUTPUT.
#
# One ls-remote instead of a checkout that is allowed to fail: a checkout of a
# missing branch retries three times with 10–20 s waits, about 30 s per
# sibling per job. Only "no such branch" (exit 2) falls back to main; an auth
# or network failure fails the step rather than quietly testing main.
set -euo pipefail
out=$1 repo=$2 key=${3:-}
head=${GITHUB_HEAD_REF:-}
if [ -z "$head" ]; then
  echo "$out=main" >>"$GITHUB_OUTPUT"
  exit 0
fi
if [ -n "$key" ]; then
  kf=$(mktemp)
  trap 'rm -f "$kf"' EXIT
  printf '%s\n' "$key" >"$kf"
  chmod 600 "$kf"
  url="git@github.com:$repo.git"
  export GIT_SSH_COMMAND="ssh -i $kf -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
else
  url="https://github.com/$repo.git"
fi
ref=main
for want in "$head" "${GITHUB_BASE_REF:-}"; do
  [ -n "$want" ] && [ "$want" != main ] || continue
  rc=0
  git ls-remote --exit-code --heads "$url" "refs/heads/$want" >/dev/null || rc=$?
  case $rc in
    0) ref=$want; break ;;
    2) ;;
    *) echo "ls-remote $repo failed ($rc)" >&2; exit "$rc" ;;
  esac
done
echo "$repo: $ref"
echo "$out=$ref" >>"$GITHUB_OUTPUT"
