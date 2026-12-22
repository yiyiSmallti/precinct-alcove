#!/usr/bin/env bash
# Checks auto-release.sh end to end on a scratch copy of this repository:
# a bare "origin" whose main is set per case, and a clone of it in which
# the script runs as release.yml runs it. It reads the releases and pull
# request titles of yiyiSmallti/precinct-alcove with gh, and pushes only
# to the scratch origin.
#
# Usage: .github/scripts/auto-release-test.sh [<main to start from>]
# (origin/main by default; its mygo.json version must be tagged and
# published, with app changes merged since).
set -uo pipefail

src=$(git rev-parse --show-toplevel)
script=$src/.github/scripts/auto-release.sh
start=$(git rev-parse "${1:-origin/main}^{commit}")
cur=$(git show "$start:mygo.json" | jq -r .version)
next=${cur%.*}.$(( ${cur##*.} + 1 ))
export GH_REPO=yiyiSmallti/precinct-alcove
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
origin=$tmp/origin.git
git clone -q --bare "$src" "$origin"
base_tags=$(git -C "$origin" tag -l | sort)
as=(-c user.name=test -c user.email=test@example.com)

pass=0 fail=0
check() {
  local name=$1; shift
  if "$@" >/dev/null 2>&1; then echo "  PASS $name"; pass=$((pass + 1))
  else echo "  FAIL $name"; fail=$((fail + 1)); fi
}

# Points origin's main at $1 and drops the tags earlier cases made.
reset_origin() {
  git -C "$origin" update-ref refs/heads/main "$1"
  comm -13 <(echo "$base_tags") <(git -C "$origin" tag -l | sort) | while read -r t; do
    [ -z "$t" ] || git -C "$origin" tag -d "$t" >/dev/null
  done
}

# Makes commits on $1 in a scratch clone; reads "path<TAB>content" lines,
# a blank line ends a commit. Prints the last commit.
make_commits() {
  local from=$1 dir=$tmp/build n=0 path content
  rm -rf "$dir"; git clone -q "$origin" "$dir"; git -C "$dir" checkout -q --detach "$from"
  while IFS=$'\t' read -r path content; do
    if [ -z "$path" ]; then
      n=$((n + 1))
      git -C "$dir" add -A
      GIT_COMMITTER_DATE="2030-01-0${n}T00:00:00Z" GIT_AUTHOR_DATE="2030-01-0${n}T00:00:00Z" \
        git -C "$dir" "${as[@]}" commit -q -m "case commit $n"
      continue
    fi
    mkdir -p "$dir/$(dirname "$path")"
    if [ "$path" = mygo.json ]; then
      perl -0pi -e 's/("version":\s*")[^"]*(")/${1}'"$content"'${2}/' "$dir/mygo.json"
    elif [ "$path" = CHANGELOG.md ]; then
      local v=${content%%|*} line=${content#*|}
      awk -v h="## $v" -v l="$line" '!d && /^## / { print h; print ""; print l; print ""; d = 1 } { print }' \
        "$dir/CHANGELOG.md" > "$dir/c.new" && mv "$dir/c.new" "$dir/CHANGELOG.md"
    else
      printf '%s\n' "$content" > "$dir/$path"
    fi
  done
  git -C "$dir" push -q "$origin" "HEAD:refs/cases/$RANDOM$RANDOM"
  git -C "$dir" rev-parse HEAD
}

# Runs the script in a fresh clone of origin; sets out, code, work.
run() {
  work=$tmp/work
  rm -rf "$work" "$tmp/output"; git clone -q "$origin" "$work"
  : > "$tmp/output"
  out=$(cd "$work" && GITHUB_OUTPUT=$tmp/output "$script" "$@" 2>&1); code=$?
  printf '%s\n' "$out" | sed 's/^/    | /'
}

main_of() { git -C "$origin" rev-parse refs/heads/main; }
has_output() { grep -qxF "$1" "$tmp/output"; }
tag_at() { [ "$(git -C "$origin" rev-parse "refs/tags/$1^{commit}" 2>/dev/null)" = "$2" ]; }
show() { git -C "$origin" show "$1"; }
notes_of() { show "$1:CHANGELOG.md" | awk -v h="## $2" '$0 == h { f = 1; next } f && /^## / { exit } f && NF { print }'; }
only_version_changed() { [ "$(git -C "$origin" diff --numstat "$1" "$2" -- mygo.json | cut -f1,2)" = "1	1" ]; }

echo "start: $start ($cur), next: $next"

echo "case: nothing changed since v$cur"
reset_origin "$(git rev-parse "v$cur^{commit}")"
before=$(main_of)
run
check "exits 0" test "$code" = 0
check "release=false" has_output release=false
check "main untouched" test "$(main_of)" = "$before"

echo "case: only tests, docs, e2e and changes/ since v$cur"
c=$(make_commits "v$cur" <<'EOF'
e2e/zz-case.txt	x
docs/zz-case.md	x
internal/zz_case_test.go	package internal
changes/zz-case.md	- 一条
README.dev.md	x
mobile/ios/zz-case.swift	x
mobile/android/test/zz-case.java	x
mobile/android/README.md	x

EOF
)
reset_origin "$c"
run
check "exits 0" test "$code" = 0
check "release=false" has_output release=false
check "main untouched" test "$(main_of)" = "$c"

echo "case: merged pull requests without changes/ notes"
reset_origin "$start"
run
r=$(main_of)
check "exits 0" test "$code" = 0
check "release=true" has_output release=true
check "version=$next" has_output "version=$next"
check "sha is main" has_output "sha=$r"
check "release commit on the old main" test "$(git -C "$origin" rev-parse "$r^")" = "$start"
check "annotated tag v$next at it" tag_at "v$next" "$r"
check "tag is annotated" test "$(git -C "$origin" cat-file -t "v$next")" = tag
check "mygo.json changes only the version line" only_version_changed "$start" "$r"
check "mygo.json says $next" test "$(show "$r:mygo.json" | jq -r .version)" = "$next"
check "section $next before $cur" bash -c "git -C '$origin' show '$r:CHANGELOG.md' | grep -E '^## ' | head -2 | tr '\n' ' ' | grep -qxF '## $next ## $cur '"
titles=$(notes_of "$r" "$next")
check "notes are pull request titles" test -n "$titles"
check "titles lose conventional prefixes" bash -c "! grep -qE '^- [a-z]+(\\([^)]*\\))?: ' <<<\"\$1\"" _ "$titles"
check "the rest of CHANGELOG.md is unchanged" test "$(show "$start:CHANGELOG.md")" = "$(show "$r:CHANGELOG.md" | awk -v h="## $next" '$0 == h { s = 1; next } s && /^## / { s = 0 } !s')"
echo "    notes:"; printf '%s\n' "$titles" | sed 's/^/      /'

echo "case: changes/ notes, ordered by when they were added"
c=$(make_commits "$start" <<'EOF'
changes/README.md	说明
changes/zz-older.md	- 先合并的一条
internal/zz_case.txt	x

changes/aa-newer.md	后合并的一条，没写破折号
changes/aa-newer2.md	- 同一次合并的第二个文件
changes/中文名.md	- 中文文件名的一条

EOF
)
reset_origin "$c"
run
r=$(main_of)
notes=$(notes_of "$r" "$next")
check "exits 0" test "$code" = 0
check "version=$next" has_output "version=$next"
check "notes are the lines in order" test "$notes" = "$(printf '%s\n' '- 先合并的一条' '- 后合并的一条，没写破折号' '- 同一次合并的第二个文件' '- 中文文件名的一条')"
check "used notes are removed" test -z "$(git -C "$origin" ls-tree --name-only "$r" changes/ | grep -v README.md)"
check "changes/README.md stays" git -C "$origin" cat-file -e "$r:changes/README.md"

echo "case: main moves while releasing"
racer=$(make_commits "$start" <<'EOF'
docs/zz-race.md	x

EOF
)
reset_origin "$start"
work=$tmp/work
rm -rf "$work" "$tmp/output" "$tmp/raced"; git clone -q "$origin" "$work"; : > "$tmp/output"
cat > "$work/.git/hooks/pre-push" <<EOF
#!/bin/sh
[ -e "$tmp/raced" ] && exit 0
touch "$tmp/raced"
env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE git -C "$tmp/build" push -q "$origin" "$racer:refs/heads/main"
EOF
chmod +x "$work/.git/hooks/pre-push"
out=$(cd "$work" && GITHUB_OUTPUT=$tmp/output "$script" 2>&1); code=$?
printf '%s\n' "$out" | sed 's/^/    | /'
r=$(main_of)
check "exits 0" test "$code" = 0
check "it raced" test -e "$tmp/raced"
check "started over" grep -q 'starting over' <<<"$out"
check "release commit on the moved main" test "$(git -C "$origin" rev-parse "$r^")" = "$racer"
check "tag v$next at it" tag_at "v$next" "$r"
check "sha is main" has_output "sha=$r"

echo "case: version set by hand, with notes in CHANGELOG.md and changes/"
c=$(make_commits "$start" <<'EOF'
mygo.json	0.9.0
CHANGELOG.md	0.9.0|- 手写的一条
changes/zz-more.md	- 另加的一条

EOF
)
reset_origin "$c"
run
r=$(main_of)
check "exits 0" test "$code" = 0
check "version=0.9.0" has_output version=0.9.0
check "one 0.9.0 section" test "$(show "$r:CHANGELOG.md" | grep -cxF '## 0.9.0')" = 1
check "notes keep the written line first" test "$(notes_of "$r" 0.9.0)" = "$(printf '%s\n' '- 手写的一条' '- 另加的一条')"
check "mygo.json still 0.9.0" test "$(show "$r:mygo.json" | jq -r .version)" = 0.9.0
check "tag v0.9.0 at main" tag_at v0.9.0 "$r"

echo "case: version set by hand, notes written, nothing else"
c=$(make_commits "$start" <<'EOF'
mygo.json	0.9.0
CHANGELOG.md	0.9.0|- 手写的一条

EOF
)
reset_origin "$c"
run
check "exits 0" test "$code" = 0
check "no release commit" test "$(main_of)" = "$c"
check "tag v0.9.0 at the merge" tag_at v0.9.0 "$c"

echo "case: the current version is tagged but not published"
c=$(make_commits "$start" <<'EOF'
mygo.json	0.1.99
CHANGELOG.md	0.1.99|- 一条

EOF
)
git -C "$origin" tag v0.1.99 "$c"
c2=$(make_commits "$c" <<'EOF'
resources/zz-case.txt	x

EOF
)
reset_origin "$c2"; git -C "$origin" tag v0.1.99 "$c"
run
check "fails" test "$code" != 0
check "says so" grep -q 'v0.1.99 is tagged but not published' <<<"$out"
check "main untouched" test "$(main_of)" = "$c2"

echo "case: that tag deleted, the next push releases the version again"
reset_origin "$c2"
run
r=$(main_of)
check "exits 0" test "$code" = 0
check "version=0.1.99" has_output version=0.1.99
check "no release commit needed" test "$r" = "$c2"
check "tag v0.1.99 at main" tag_at v0.1.99 "$r"

echo "case: the current version is a prerelease"
c=$(make_commits "v0.1.8-rc.2" <<'EOF'
resources/zz-case.txt	x

EOF
)
reset_origin "$c"
run
check "fails" test "$code" != 0
check "says so" grep -q 'is a prerelease' <<<"$out"
check "main untouched" test "$(main_of)" = "$c"

echo "case: --dry-run"
reset_origin "$start"
run --dry-run
check "exits 0" test "$code" = 0
check "says what it would release" grep -q "would release $next" <<<"$out"
check "main untouched" test "$(main_of)" = "$start"
check "no tag" bash -c "! git -C '$origin' rev-parse -q --verify refs/tags/v$next"
check "no GITHUB_OUTPUT" test ! -s "$tmp/output"
check "work tree clean" test -z "$(git -C "$work" status --porcelain)"

echo "passed $pass, failed $fail"
[ "$fail" = 0 ]
