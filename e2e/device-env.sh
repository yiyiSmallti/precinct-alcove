# Sourced by org.sh and personal.sh. ROOT and W belong to the calling suite.
DOVETAIL_SIBLING=precinct-dovetail
case "${ROOT##*/}" in
  precinct-alcove-*) DOVETAIL_SIBLING="precinct-dovetail-${ROOT##*/precinct-alcove-}" ;;
esac

device_runtime() {
  local plat=""
  case "$(uname -s)-$(uname -m)" in
    Darwin-arm64) plat=darwin-arm64 ;;
    Darwin-x86_64) plat=darwin-amd64 ;;
  esac
  local rt="$ROOT/resources/$plat/runtime"
  export ALCOVE_E2E_NODE="${ALCOVE_E2E_NODE:-$rt/node}"
  export ALCOVE_E2E_INDEX_BIN="${ALCOVE_E2E_INDEX_BIN:-$rt/index/bin.js}"
  export ALCOVE_RUNTIME_MODULES="${ALCOVE_RUNTIME_MODULES:-$rt/node_modules}"
  [ -x "$ALCOVE_E2E_NODE" ] && [ -f "$ALCOVE_E2E_INDEX_BIN" ] && [ -f "$ALCOVE_RUNTIME_MODULES/@earendil-works/pi-ai/dist/index.js" ] ||
    fail "set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES"
}

device_env() {
  unset ALCOVE_E2E_DSH ALCOVE_E2E_TOOLDIR DSH_NODE_MODULES ALCOVE_E2E_DSH_COMMAND ALCOVE_E2E_DSH_PLUGIN CLOISTER_E2E_DAILY_TGZ
  device_path
}

device_path() {
  local dirs dir clean="" filtered file n=0
  IFS=: read -r -a dirs <<< "$PATH"
  for dir in "${dirs[@]}"; do
    [ -n "$dir" ] || continue
    if [ -x "$dir/dsh" ]; then
      # A shared bin directory can also contain git, sqlite3, or the Node
      # executable. Keep the other commands in their original search order.
      dir=$(cd "$dir" && pwd)
      filtered="$W/device-path-$n"
      mkdir -p "$filtered"
      for file in "$dir"/*; do
        [ -x "$file" ] && [ -f "$file" ] && [ "${file##*/}" != dsh ] || continue
        ln -s "$file" "$filtered/${file##*/}"
      done
      dir="$filtered"
      n=$((n+1))
    fi
    clean="${clean:+$clean:}$dir"
  done
  export PATH="$clean"
}

# Select the two exact filenames from the same build. Only org needs the cloud bundle.
daily_packages() {
  local dir="$DOVETAIL/plugins/alcove/daily" version
  version=$("$ALCOVE_E2E_NODE" -p 'require(process.argv[1]).version' "$dir/package.json")
  DOVETAIL_DAILY_TGZ=${DOVETAIL_DAILY_TGZ:-$dir/dist/precinct-daily-$version.tgz}
  if [ "$1" = org ]; then
    CLOUD_DAILY=${CLOISTER_E2E_DAILY_TGZ:-$dir/dist/precinct-daily-dsh-$version.tgz}
  fi
  if [ ! -f "$DOVETAIL_DAILY_TGZ" ] || { [ "$1" = org ] && [ ! -f "$CLOUD_DAILY" ]; }; then
    "$dir/build.sh"
  fi
  [ -f "$DOVETAIL_DAILY_TGZ" ] || fail "missing device package: $DOVETAIL_DAILY_TGZ"
  if [ "$1" = org ]; then
    [ -f "$CLOUD_DAILY" ] && [ "${CLOUD_DAILY##*/}" = "precinct-daily-dsh-$version.tgz" ] || fail "missing cloud dsh bundle for $version"
  fi
  export DOVETAIL_DAILY_TGZ
}
