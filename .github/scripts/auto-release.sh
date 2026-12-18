#!/usr/bin/env bash
# Decides whether main has something to release and, if so, makes the
# release: release.yml runs it on every push to main, so that merging is
# all it takes to ship.
#
# - The version in mygo.json has no tag yet (a PR set it by hand): release
#   that version.
# - It has a tag and main changed files that go into the app since then
#   (not e2e/, docs/, invariants/, site/, changes/, .github/, the iPhone
#   app, which TestFlight ships on its own, the Android app's tests,
#   *_test.go, the Markdown at the top or in mobile/): release the next
#   patch version. The Android app ships with each version, so a change
#   to it is one.
# - Otherwise there is nothing to release.
#
# The notes of the release, the version's section of CHANGELOG.md, are the
# lines of changes/*.md (each line a "- " item; changes/README.md says how
# to write them), oldest first, after what the section already has. With
# neither, they are the titles of the merged pull requests that changed
# the app. The release commit sets the version in mygo.json, writes the
# section and removes the used changes/*.md; it and the tag v<version> are
# pushed to main together. When main moved in the meantime, it starts over
# from the new main, up to five times.
#
# A tag pushed with a workflow's GITHUB_TOKEN, like that commit, starts no
# other run, so release.yml goes on to build and publish in the same run.
#
# Usage: .github/scripts/auto-release.sh [--dry-run]
#
# --dry-run looks at HEAD instead of fetching main and only prints what it
# would release. Otherwise the working tree must be clean: it is left
# detached at the release commit, which release.yml then builds.
#
# Env: GH_TOKEN (and GH_REPO outside a clone of the repository) to look up
# releases and pull request titles; GITHUB_OUTPUT gets release=, version=,
# prerelease= and sha= (printed when unset); REMOTE (origin) and BRANCH
# (main) say where main is.
set -euo pipefail
# Paths as they are, not quoted, so that changes/任务.md works.
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.quotePath GIT_CONFIG_VALUE_0=false

dry_run=false
[ "${1:-}" = --dry-run ] && dry_run=true
remote=${REMOTE:-origin}
branch=${BRANCH:-main}
as_bot=(-c user.name=github-actions -c 'user.email=41898282+github-actions[bot]@users.noreply.github.com')

output() {
  if [ -n "${GITHUB_OUTPUT:-}" ] && ! $dry_run; then
    printf '%s\n' "$@" >> "$GITHUB_OUTPUT"
  else
    printf 'output: %s\n' "$@"
  fi
}

# The paths of a diff that go into the app.
releasable() {
  grep -vE '^(e2e|docs|invariants|site|changes|\.github|mobile/(ios|AlcoveKit|android/test))/|^[^/]+\.md$|^mobile/(.*/)?[^/]+\.md$|^(LICENSE|\.gitignore)$|_test\.go$' || true
}

# The changes/*.md of $1, oldest first by the commit that added them.
fragments() {
  local base=$1 f t
  git ls-tree --name-only "$base" changes/ | grep -E '^changes/.+\.md$' | grep -vxF changes/README.md |
    while IFS= read -r f; do
      t=$(git log --diff-filter=A --format=%ct "$base" -- "$f" | tail -n 1)
      printf '%s\t%s\n' "${t:-0}" "$f"
    done | LC_ALL=C sort -k1,1n -k2,2 | cut -f2- || true
}

# Each non-empty line of the fragments is an item.
fragment_notes() {
  local base=$1 f
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    git show "$base:$f" | sed -E -e 's/[[:space:]]+$//' -e '/^$/d' -e '/^- /!s/^/- /'
  done
}

# The body of the "## $2" section of CHANGELOG.md at $1. awk reads to the
# end: leaving early would kill git show with SIGPIPE, and pipefail the run.
section() {
  git show "$1:CHANGELOG.md" | awk -v h="## $2" '$0 == h { f = 1; next } /^## / { f = 0 } f && NF { print }'
}

# "- <title>" for each merge since $1 up to $2 that changed the app.
pr_titles() {
  local since=$1 base=$2 sha subject n title
  git log --first-parent --reverse --format='%H%x09%s' "$since..$base" |
    while IFS=$'\t' read -r sha subject; do
      [ -n "$(git diff --name-only "$sha^1" "$sha" | releasable)" ] || continue
      title=$subject
      if [[ $subject =~ ^Merge\ pull\ request\ \#([0-9]+) ]]; then
        n=${BASH_REMATCH[1]}
        title=$(gh pr view "$n" --json title --jq .title </dev/null) || { echo "::error::Cannot read the title of #$n" >&2; exit 1; }
      fi
      title=$(sed -E -e 's/[[:space:]]*\(#[0-9]+\)$//' -e 's/^[A-Za-z]+(\([^)]*\))?!?:[[:space:]]*//' <<<"$title")
      printf -- '- %s\n' "$title"
    done
}

# Decides on $1; sets release, version, since, manual and notes_file.
decide() {
  local base=$1 cur tag draft
  cur=$(git show "$base:mygo.json" | jq -r .version)
  tag=v$cur
  manual=false
  if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
    git merge-base --is-ancestor "$tag" "$base" \
      || { echo "::error::$tag is not on $branch, though $branch's mygo.json says $cur" >&2; return 1; }
    if [ -z "$(git diff --name-only "$tag" "$base" | releasable)" ]; then
      echo "Nothing in the app changed since $tag."
      release=false
      return 0
    fi
    [[ $cur != *-* ]] \
      || { echo "::error::$cur is a prerelease; set the next version in mygo.json by hand" >&2; return 1; }
    # A version whose run failed would be skipped for good. Rerun the
    # failed jobs of that run; or delete the tag, and the next push to
    # main releases that version again from all of main.
    draft=$(gh release view "$tag" --json isDraft --jq .isDraft 2>/dev/null) || draft=missing
    [ "$draft" = false ] \
      || { echo "::error::$tag is tagged but not published ($draft); rerun the failed jobs of its release run, or delete the tag to release it again with the next push to $branch" >&2; return 1; }
    version=${cur%.*}.$(( ${cur##*.} + 1 ))
    since=$tag
  else
    manual=true
    version=$cur
    since=$(git describe --tags --abbrev=0 --match 'v[0-9]*' "$base" 2>/dev/null || true)
  fi
  release=true
  notes_file=$(mktemp)
  { section "$base" "$version"; fragments "$base" | fragment_notes "$base"; } > "$notes_file"
  if [ ! -s "$notes_file" ]; then
    [ -n "$since" ] || { echo "::error::No changes/*.md and no tag to list merged pull requests since" >&2; return 1; }
    pr_titles "$since" "$base" > "$notes_file"
  fi
  [ -s "$notes_file" ] || { echo "::error::No notes for $version" >&2; return 1; }
}

# Writes version and notes into the working tree at $1 and commits them
# when anything changed.
commit_release() {
  local base=$1 f
  git checkout -q --detach "$base"
  perl -0pi -e 's/("version":\s*")[^"]*(")/${1}'"$version"'${2}/' mygo.json
  [ "$(jq -r .version mygo.json)" = "$version" ] || { echo "::error::Could not set the version in mygo.json" >&2; return 1; }
  local exists=0
  grep -qxF "## $version" CHANGELOG.md && exists=1
  awk -v h="## $version" -v notes="$notes_file" -v exists="$exists" '
    function emit(  l) { print h; print ""; while ((getline l < notes) > 0) print l; print ""; done = 1 }
    $0 == h { emit(); skip = 1; next }
    skip && /^## / { skip = 0 }
    skip { next }
    !exists && !done && /^## / { emit() }
    { print }
    END { if (!done) { print ""; emit() } }
  ' CHANGELOG.md > CHANGELOG.md.new
  mv CHANGELOG.md.new CHANGELOG.md
  fragments "$base" | while IFS= read -r f; do [ -z "$f" ] || git rm -q -- "$f"; done
  git add mygo.json CHANGELOG.md
  if ! git diff --cached --quiet; then
    git "${as_bot[@]}" commit -q -m "Release Alcove $version"
  fi
}

if $dry_run; then
  decide HEAD
  if [ "$release" = true ]; then
    echo "A merge to $branch now would release $version$($manual && echo ' (the version in mygo.json)') with these notes:"
    cat "$notes_file"
  fi
  exit 0
fi

[ -z "$(git status --porcelain)" ] || { echo "::error::The working tree is not clean" >&2; exit 1; }
for attempt in 1 2 3 4 5; do
  git fetch -q --tags --force "$remote" "+refs/heads/$branch:refs/remotes/$remote/$branch"
  base=$(git rev-parse "refs/remotes/$remote/$branch")
  decide "$base"
  if [ "$release" != true ]; then
    output release=false
    exit 0
  fi
  commit_release "$base"
  tag=v$version
  git tag -d "$tag" >/dev/null 2>&1 || true
  git "${as_bot[@]}" tag -a "$tag" -m "$tag"
  if git push --atomic "$remote" "HEAD:refs/heads/$branch" "refs/tags/$tag"; then
    echo "Released $version from $base as $(git rev-parse HEAD):"
    cat "$notes_file"
    prerelease=false
    [[ $version == *-* ]] && prerelease=true
    output release=true "version=$version" "prerelease=$prerelease" "sha=$(git rev-parse HEAD)"
    exit 0
  fi
  echo "::warning::$branch moved or $tag appeared while releasing (attempt $attempt); starting over"
  git tag -d "$tag" >/dev/null 2>&1 || true
  git reset -q --hard
  sleep $((attempt * 3))
done
echo "::error::Could not push the release to $branch after 5 attempts" >&2
exit 1
