#!/usr/bin/env bash
# Prints the file name of a macOS platform's disk image, the one mygo gives
# its images: installer/dmg/name.sh darwin-arm64 -> alcove-0.1.0-arm64.dmg
set -euo pipefail
python3 - "$(dirname "$0")/../../mygo.json" "${1#darwin-}" <<'PY'
import json, sys
c = json.load(open(sys.argv[1]))
print(f'{c.get("slug") or c["name"].lower()}-{c["version"]}-{sys.argv[2]}.dmg')
PY
