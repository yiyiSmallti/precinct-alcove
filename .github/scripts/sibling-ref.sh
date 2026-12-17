#!/usr/bin/env bash
# sibling-ref.sh <output name> <owner/repo> [ssh key]
# Picks which ref of a sibling repository CI checks out: the branch named like
# this pull request's head when the sibling has one, else main. Writes
# <output name>=<ref> to $GITHUB_OUTPUT.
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
rc=0
git ls-remote --exit-code --heads "$url" "refs/heads/$head" >/dev/null || rc=$?
case $rc in
  0) ref=$head ;;
  2) ref=main ;;
  *) echo "ls-remote $repo failed ($rc)" >&2; exit "$rc" ;;
esac
echo "$repo: $ref"
echo "$out=$ref" >>"$GITHUB_OUTPUT"
