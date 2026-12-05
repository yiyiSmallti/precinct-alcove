#!/usr/bin/env bash
# Build the real runtime plugins and dsh archive, generate the old seed,
# then verify the current Alcove with both e2e tags.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
runtimes=$(cd "${PRECINCT_RUNTIMES_DIR:?set PRECINCT_RUNTIMES_DIR to precinct-runtimes}" && pwd)
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin-arm64 ;;
  Darwin-x86_64) platform=darwin-amd64 ;;
  *) echo "The dsh suite requires a macOS runtime plugin build" >&2; exit 2 ;;
esac
: "${ALCOVE_E2E_NODE:?set ALCOVE_E2E_NODE}" "${ALCOVE_E2E_INDEX_BIN:?set ALCOVE_E2E_INDEX_BIN}" "${ALCOVE_RUNTIME_MODULES:?set ALCOVE_RUNTIME_MODULES}"
test -x "$ALCOVE_E2E_NODE"
test -f "$ALCOVE_E2E_INDEX_BIN"
test -f "$ALCOVE_RUNTIME_MODULES/@earendil-works/pi-ai/dist/index.js"
export PATH="$(dirname "$ALCOVE_E2E_NODE"):$PATH"
# Keep the checkout and output paths short enough for historical pnpm's
# tarball store filenames and for Alcove's Unix sockets.
export TMPDIR=/tmp
work=$(mktemp -d /tmp/a5dsh.XXXXXXXX)
legacy="$work/old"
report_dir=${ALCOVE_E2E_REPORT_DIR:-"$root/e2e/report"}
mkdir -p "$report_dir"
cleanup() {
  if [ -f "$legacy/.git" ]; then
    git -C "$root" worktree remove --force "$legacy"
  fi
  rm -rf "$work"
}
trap cleanup EXIT

"$runtimes/build.sh" "$work/plugins" pi codex dsh
archive=$("$runtimes/dsh/build-archive.sh" "$platform" "$work/archives")
tar -xzf "$archive" -C "$work"
entry="$work/dsh/node_modules/@deepseek-ai/dsh/lib/bin.js"
test -f "$entry"
printf '#!/usr/bin/env bash\nexec %q %q "$@"\n' "$ALCOVE_E2E_NODE" "$entry" > "$work/dsh-command"
chmod +x "$work/dsh-command"
export ALCOVE_E2E_DSH_COMMAND="$work/dsh-command"
for provider in pi codex dsh; do
  packages=("$work/plugins/precinct-$provider-"*.tgz)
  test "${#packages[@]}" -eq 1
  test -f "${packages[0]}"
  var="ALCOVE_E2E_$(printf '%s' "$provider" | tr '[:lower:]' '[:upper:]')_PLUGIN"
  export "$var=${packages[0]}"
done

if [ -z "${ALCOVE_E2E_LEGACY_SEED:-}" ]; then
  git -C "$root" worktree add --detach "$legacy" 841ae3e14adbbfd8afb2422f4976dad399683ddc
  # Only the historical host requires pnpm. Use a short private prefix.
  npm install --prefix "$work/seed-tools" --no-audit --no-fund pnpm@10.28.0
  export ALCOVE_E2E_LEGACY_SEED="$work/seed"
  (
    cd "$legacy"
    ALCOVE_E2E_DSH="$entry" \
    ALCOVE_E2E_TOOLDIR="$work/seed-tools/node_modules/.bin" \
    ALCOVE_E2E_SEED_OUT="$ALCOVE_E2E_LEGACY_SEED" \
    go test -tags e2e ./e2e -count=1 -timeout=10m -run '^TestSeedLegacyDSH$' -v
  ) 2>&1 | tee "$report_dir/legacy-seed.log"
fi
test -s "$ALCOVE_E2E_LEGACY_SEED/manifest.json"
test -d "$ALCOVE_E2E_LEGACY_SEED/workspace"
(
  cd "$root"
  ROOT="$root" W="$work"
  source e2e/device-env.sh
  device_path
  go test -tags 'e2e dsh' ./e2e -count=1 -timeout=30m -v
) 2>&1 | tee "$report_dir/dsh-suite.log"
for test_name in TestBridge TestPreviewDSH TestWebSearchModelDSH TestModelTuningDSH TestPreinstallRemoveDSH TestLegacyDSHResume; do
  grep -q "^--- PASS: $test_name " "$report_dir/dsh-suite.log" ||
    { echo "required $test_name did not pass" >&2; exit 1; }
done
