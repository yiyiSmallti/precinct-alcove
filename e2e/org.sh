#!/usr/bin/env bash
# 组织版整链验收（Charter 架构文档第 7 节第 8 条的组织那条）：跑 e2e 的 TestOrgChain。
# 真实的：Alcove 核心、daily 与 cloister 两个插件、Cloister（access、sync、bothost）、成员在云端的 bot
# （daily-tools 引擎，从 DOVETAIL_DIR 打包，跑在单独安装的云端 dsh 里）、Gatehouse（org 模式）与它的 gatehouse-cloister
# 插件。假的：两个模型提供方、企业微信；云沙盒编排默认也是假的，云端任务一段记为没验。
# ALCOVE_E2E_SANDBOX=1 时云端任务跑在真实沙盒里（Cloister 的编排服务，containerd，沙盒里是它的替身 runner）：
# 云要 root，经 sudo 起（要免密 sudo、containerd 在 CONTAINERD_ADDRESS，默认 /run/containerd/containerd.sock）。
# 再另起一朵带替身 Gitea、由 access 给成员开 Gitea 账号的云（CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1）跑 TestOrgCode：
# 组织代码类 Issue（ADR 0011 C5、ADR 0013 S5）；再起一朵同样的云跑 TestOrgCodeMemberBot：组织策略打开开关后，
# 成员自己的 bot 按仓库接组织代码 Issue（ADR 0012 第 8 节）。
# 整链之前先跑 TestBotCancelEnded：组织工作区里停下的执行者再取消，一次成功（不用云，只用上面的 daily 包）。
# 写出 e2e/report/bot-cancel-ended.md、e2e/report/org-chain.md、e2e/report/org-code.md、e2e/report/org-code-memberbot.md。
# ALCOVE_E2E_ORG_ONLY=code 时只跑后两段，=memberbot 时只跑最后一段。
#
# 用法：e2e/org.sh        要 DATABASE_URL（一个能 CREATE DATABASE 的 Postgres）、go、node ≥ 22.18、pnpm
#   DOVETAIL_DIR、CLOISTER_DIR、GATEHOUSE_DIR   三个仓库的检出，默认是本仓库旁边的 precinct-*；
#                                              precinct-cloister 里要先装好依赖（npm ci）
#   PSTACK_DIR   precinct-pstack 的检出（TestOrgCode 装上 pstack），默认是本仓库旁边的 precinct-pstack
#   DOVETAIL_DAILY_TGZ、DOVETAIL_CLOISTER_TGZ   打好的两个插件包；不给就从 DOVETAIL_DIR 取包，缺包时构建
#   CLOISTER_E2E_DAILY_TGZ   云端 dsh 版 daily 包，默认取同一版本的 dist/precinct-daily-dsh-<ver>.tgz
#   ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES
#                                              随包运行时；不给就用 resources/<平台>/runtime
#
# 启动顺序绕不开一个环：Cloister 起来时就得知道网关地址（它把地址连同令牌发给设备），而网关要等 Cloister
# 起来才知道它的地址和密钥。所以先挑定网关的端口告诉 Cloister，Cloister 起来后，测试再在那个端口上起网关。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
W=$(mktemp -d)
CLOUD_PID=""
CLOUD_LOG=/dev/null
# 带真实沙盒时云是 root 的进程：查它在不在、停它都得经 sudo。
SUDO=""; [ "${ALCOVE_E2E_SANDBOX:-}" = 1 ] && SUDO=sudo
alive() { ps -p "$CLOUD_PID" >/dev/null 2>&1; }
stop_cloud() {
  if [ -n "$CLOUD_PID" ] && alive; then
    $SUDO kill -TERM "$CLOUD_PID" 2>/dev/null || true
    wait "$CLOUD_PID" 2>/dev/null || true
  fi
  CLOUD_PID=""
}
cleanup() {
  rc=$?
  stop_cloud
  rm -rf "$W"
  exit "$rc"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# 调用者给的路径可以是相对的；下面会切目录，先按当前目录定成绝对路径。
abs() { case "$1" in /*) printf '%s' "$1" ;; *) printf '%s/%s' "$PWD" "$1" ;; esac; }
for v in DOVETAIL_DAILY_TGZ DOVETAIL_CLOISTER_TGZ ALCOVE_E2E_NODE ALCOVE_E2E_INDEX_BIN ALCOVE_RUNTIME_MODULES CLOISTER_E2E_DAILY_TGZ; do
  if [ -n "${!v:-}" ]; then export "$v=$(abs "${!v}")"; fi
done

. "$ROOT/e2e/device-env.sh"
device_runtime
[ -n "${DATABASE_URL:-}" ] || fail "DATABASE_URL is needed (a Postgres that may CREATE DATABASE)"

repo() { (cd "${1:-$ROOT/../$2}" 2>/dev/null && pwd) || fail "no $2 checkout: set $3"; }
DOVETAIL=$(repo "${DOVETAIL_DIR:-}" "${DOVETAIL_SIBLING}" DOVETAIL_DIR)
CLOISTER=$(repo "${CLOISTER_DIR:-}" precinct-cloister CLOISTER_DIR)
GATEHOUSE=$(repo "${GATEHOUSE_DIR:-}" precinct-gatehouse GATEHOUSE_DIR)
export ALCOVE_E2E_PSTACK_DIR=$(repo "${PSTACK_DIR:-}" precinct-pstack PSTACK_DIR)
[ -d "$CLOISTER/node_modules" ] || fail "precinct-cloister has no node_modules: run npm ci there first"

# 宿主版本：测试按 mygo.json 的版本起 Alcove。兄弟仓库同名分支里的插件可能已经要「这个分支合并后发的版本」
# （合并到 main 自动发下一个修订号），这时按那个版本起，别的情况照旧按 mygo.json，要的更高就直接失败。
if [ -z "${ALCOVE_E2E_ALCOVE_VERSION:-}" ]; then
  cur=$(sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' "$ROOT/mygo.json" | head -1)
  next=$(echo "$cur" | awk -F. '{printf "%d.%d.%d", $1, $2, $3+1}')
  for pj in "$DOVETAIL/plugins/alcove/daily/package.json" "$DOVETAIL/plugins/alcove/cloister/package.json"; do
    min=$(sed -n 's/^ *"host": *">=\([0-9.]*\).*/\1/p' "$pj" | head -1)
    [ -z "$min" ] || [ "$min" = "$cur" ] || [ "$(printf '%s\n%s\n' "$min" "$cur" | sort -V | tail -1)" = "$cur" ] && continue
    [ "$min" = "$next" ] || fail "$pj 要 Alcove >=$min，这个分支是 $cur，合并后发的是 $next"
    export ALCOVE_E2E_ALCOVE_VERSION="$next"
  done
  [ -n "${ALCOVE_E2E_ALCOVE_VERSION:-}" ] && printf '\n== 插件要 Alcove %s（这个分支合并后发的版本），宿主按 %s 起\n' "$next" "$next"
fi

printf '\n== 打插件包、构建网关（%s）\n' "$DOVETAIL"
(cd "$DOVETAIL" && go build -o "$W/dovetail" ./registry/cli)
# 赋值与 export 分开写：`export X=$(cmd)` 的退出码是 export 的，cmd 失败会被吞掉，留下一个空路径；
# 测试见到空的变量就跳过，整条验收会一步没跑却显示成功。
pack() { # pack <plugin folder name>：打包并把包的路径留在 PACKED 里
  "$DOVETAIL/plugins/alcove/$1/build.sh" >/dev/null || fail "building the $1 plugin failed"
  "$W/dovetail" pack "$DOVETAIL/plugins/alcove/$1" -o "$W/out" >/dev/null || fail "packing the $1 plugin failed"
  PACKED=$(ls "$W"/out/precinct-"$1"-*.tgz) || fail "no $1 package came out of the pack"
}
daily_packages org
if [ -z "${DOVETAIL_CLOISTER_TGZ:-}" ]; then pack cloister; DOVETAIL_CLOISTER_TGZ=$PACKED; fi
for f in "$DOVETAIL_DAILY_TGZ" "$DOVETAIL_CLOISTER_TGZ"; do [ -f "$f" ] || fail "no plugin package at $f"; done
export DOVETAIL_DAILY_TGZ DOVETAIL_CLOISTER_TGZ
(cd "$GATEHOUSE" && go build -o "$W/gatehouse" ./cmd/gatehouse)
# 插件自带的 build.sh 只出 Linux 与 Windows 的；这里按本机平台现编一个。
(cd "$DOVETAIL" && go build -o "$W/gatehouse-cloister" ./plugins/gatehouse/cloister/sidecar)
export ALCOVE_E2E_GATEHOUSE="$W/gatehouse" ALCOVE_E2E_GATEHOUSE_CLOISTER="$W/gatehouse-cloister"

printf '\n== 编译 e2e\n'
(cd "$ROOT" && go test -tags e2e -c -o "$W/e2e.test" ./e2e/)

npm install --prefix "$W/cloud-dsh" --no-audit --no-fund --silent @deepseek-ai/dsh@0.2.1-rc.5
DSH_MODULES="$W/cloud-dsh/node_modules"
# start_cloud <dir> [VAR=value...]：在 <dir> 下起一朵云，等它写出 <dir>/cloud.env 并读进来；每朵云一个新的网关端口。
start_cloud() {
  local dir=$1; shift
  mkdir -p "$dir"
  printf '\n== 起 Cloister（%s，%s）\n' "$CLOISTER" "$*"
  PORT=$("$ALCOVE_E2E_NODE" -e 's=require("net").createServer().listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')
  export ALCOVE_E2E_GATEWAY_LISTEN="127.0.0.1:$PORT"
  # 云端的引擎闲 10 秒就退：本机设的提醒在云端到点时没有引擎在跑，云端自己发出（引擎还没听说），切回本机时要先交给引擎。
  # 云端的引擎装的是上面打好的 daily 包（以 root 起的云不在调用者的检出里构建）。
  CLOUD_ENV=(CLOISTER_E2E_GATEWAY_URL="http://127.0.0.1:$PORT" CLOISTER_E2E_ENGINE=1 CLOISTER_E2E_DAILY_IDLE_S=10 DOVETAIL_DIR="$DOVETAIL" DSH_NODE_MODULES="$DSH_MODULES" CLOISTER_E2E_DAILY_TGZ="$CLOUD_DAILY" "$@")
  if [ -n "$SUDO" ]; then
    # sudo 不带调用者的环境：要的变量逐个交过去（HOME 不交，root 的 Go 与 npm 缓存不写进调用者的家目录）。
    CLOUD_ENV+=(CLOISTER_E2E_SANDBOX=1 "PATH=$PATH" "DATABASE_URL=$DATABASE_URL" "CONTAINERD_ADDRESS=${CONTAINERD_ADDRESS:-/run/containerd/containerd.sock}")
    [ -n "${GOTOOLCHAIN:-}" ] && CLOUD_ENV+=("GOTOOLCHAIN=$GOTOOLCHAIN")
    [ -n "${CLOISTER_E2E_LOG_DIR:-}" ] && CLOUD_ENV+=("CLOISTER_E2E_LOG_DIR=$CLOISTER_E2E_LOG_DIR")
    (cd "$CLOISTER" && exec sudo env "${CLOUD_ENV[@]}" node e2e/serve.ts "$dir/cloud.env") >"$dir/cloud.log" 2>&1 &
  else
    (cd "$CLOISTER" && exec env "${CLOUD_ENV[@]}" node e2e/serve.ts "$dir/cloud.env") >"$dir/cloud.log" 2>&1 &
  fi
  CLOUD_PID=$!
  CLOUD_LOG="$dir/cloud.log"
  # 先要把 daily 包装进 bot 的 daily profile。
  for _ in $(seq 3000); do
    [ -f "$dir/cloud.env" ] && break
    alive || { tail -30 "$CLOUD_LOG" >&2; fail "the cloud did not start"; }
    sleep 0.1
  done
  [ -f "$dir/cloud.env" ] || { tail -30 "$CLOUD_LOG" >&2; fail "the cloud did not come up in 5 minutes"; }
  # shellcheck disable=SC1090
  . "$dir/cloud.env"
}
# run_test <name>：跑一个测试，只认它真的跑过并通过（测试缺东西时跳过，跳过的退出码也是 0）。
run_test() {
  # 失败时也要往下走：pipefail 加 set -e 会在管道失败时直接退出，云端的日志就打不出来了。
  (cd "$ROOT/e2e" && "$W/e2e.test" -test.run "^$1\$" -test.count=1 -test.v) 2>&1 | tee "$W/$1.log" || true
  grep -q -- "^--- PASS: $1" "$W/$1.log" || { tail -150 "$CLOUD_LOG" >&2; [ -n "${ALCOVE_E2E_DUMP:-}" ] && mkdir -p "$ALCOVE_E2E_DUMP" && cp "$CLOUD_LOG" "$ALCOVE_E2E_DUMP/$1-cloud.log"; fail "$1 did not run to a pass (skipped or not run)"; }
}
device_env

ONLY=${ALCOVE_E2E_ORG_ONLY:-}
if [ -z "$ONLY" ]; then
  run_test TestBotCancelEnded
  start_cloud "$W/chain"
  printf '\n== 跑整链（网关 %s）\n' "$ALCOVE_E2E_GATEWAY_LISTEN"
  run_test TestOrgChain
  stop_cloud
fi

# 组织代码类 Issue（ADR 0011 C5、ADR 0013 S5）：另起一朵带替身 Gitea 的云，成员的 Gitea 账号与令牌由 access 给。
if [ "$ONLY" != memberbot ]; then
  start_cloud "$W/code" CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1
  printf '\n== 跑组织代码类 Issue（网关 %s，Gitea %s）\n' "$ALCOVE_E2E_GATEWAY_LISTEN" "$CLOISTER_E2E_GITEA"
  run_test TestOrgCode
  stop_cloud
fi

# 成员自己的 bot 接组织代码 Issue：一朵新云（同样由 access 给成员 Gitea 账号），组织策略从开关关着开始。
start_cloud "$W/memberbot" CLOISTER_E2E_GITEA=1 CLOISTER_E2E_FORGE=1
printf '\n== 跑成员自己的 bot 接组织代码 Issue（网关 %s，Gitea %s）\n' "$ALCOVE_E2E_GATEWAY_LISTEN" "$CLOISTER_E2E_GITEA"
run_test TestOrgCodeMemberBot
