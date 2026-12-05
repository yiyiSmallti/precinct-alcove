#!/usr/bin/env bash
# Inspect the unpacked host runtime. Signed runtime plugins stay packaged.
set -euo pipefail
case $# in
  0) cd "$(dirname "$0")/.."; set -- resources/*/runtime ;;
  1) ;;
  *) echo "usage: $0 [runtime-dir]" >&2; exit 2 ;;
esac
for dir in "$@"; do
  [ -d "$dir" ] || { echo "runtime directory missing: $dir" >&2; exit 1; }
  matches=$(find "$dir" \( -name '@deepseek-ai' -o -name pnpm -o -name 'pnpm.*' \
    -o -name '*alcove-bridge*' \) -print)
  if [ -n "$matches" ]; then
    echo "forbidden host runtime entries in $dir:" >&2
    echo "$matches" >&2
    exit 1
  fi
done
