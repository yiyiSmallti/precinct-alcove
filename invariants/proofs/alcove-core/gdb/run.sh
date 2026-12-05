#!/bin/sh
# 用 gdb 固定调度复现边车生命周期反例（真实代码，无源码修改）。
# 用法：run.sh stuck_starting | running_after_stop
# 需要 gdb；在仓库根目录之外也可运行。
set -e
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../../.." && pwd)
bin=$(mktemp -d)/sidecar.test
cd "$root"
go test -c -tags invariants_cex -gcflags='all=-N -l' -o "$bin" ./internal/plugins/sidecar/
cd "$root/internal/plugins/sidecar"
gdb -q -batch -x "$here/$1.gdb" "$bin" 2>&1 | grep -E -- '^(---|===|PASS|FAIL|ok)|_test.go|Breakpoint 1,' || true
