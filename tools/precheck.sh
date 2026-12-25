#!/usr/bin/env bash
# 推送前的快速检查：只测这次改动涉及的包，一般一两分钟。
# 挡住第一次推上去就挂的那类问题；Linux 沙盒、Windows 终端、组织版等
# 本机跑不了的部分仍交给 CI。
#
#   tools/precheck.sh            # 对比 origin/main，含未提交的改动
#   tools/precheck.sh --deps     # 另外测依赖这些包的包（慢，internal/app、internal/shell 常被带上）
#   PRECHECK_BASE=<ref> tools/precheck.sh
#
# 想每次 git push 前自动跑：git config core.hooksPath .githooks
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
# git 跑推送钩子时会导出 GIT_DIR 等变量；测试里的 `git -C <临时目录> init --bare`
# 会顺着它改掉真实仓库（把 core.bare 设成 true，所有 worktree 随之失效）。
# 已经 cd 到仓库里，git 靠当前目录就能找到它，这些变量不需要了。
unset GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_PREFIX
module=$(go list -m)

with_deps=0
for arg in "$@"; do
  case "$arg" in
    --deps) with_deps=1 ;;
    -h|--help) sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数：$arg" >&2; exit 2 ;;
  esac
done

base_ref=${PRECHECK_BASE:-origin/main}
base=$(git merge-base HEAD "$base_ref")

# 改动的文件：提交过的 + 工作区的 + 未跟踪的。删除的文件只用来定位目录。
changed=$(
  {
    git diff --name-only "$base" HEAD
    git diff --name-only HEAD
    git ls-files --others --exclude-standard
  } | sort -u
)
if [ -z "$changed" ]; then
  echo "precheck: 和 $base_ref 相比没有改动"
  exit 0
fi

step() { printf '\n== %s\n' "$*"; }
started=$(date +%s)

# 1. gofmt：只看改动的 Go 文件。
go_files=$(printf '%s\n' "$changed" | grep '\.go$' | while read -r f; do [ -f "$f" ] && echo "$f"; done || true)
if [ -n "$go_files" ]; then
  step gofmt
  bad=$(gofmt -l $go_files)
  if [ -n "$bad" ]; then
    echo "需要 gofmt：" >&2
    echo "$bad" >&2
    exit 1
  fi
fi

# 手机端的共用 Swift 包（它的测试也读 iOS 应用的源码）和推送服务：改到了、本机又有工具才测，其余交给 CI。
if printf '%s\n' "$changed" | grep -qE '^mobile/(AlcoveKit|ios)/' && [ "$(uname)" = Darwin ] && command -v swift >/dev/null; then
  step "swift test mobile/AlcoveKit"
  swift test --package-path mobile/AlcoveKit
fi
if printf '%s\n' "$changed" | grep -q '^services/push/' && command -v node >/dev/null; then
  step "node --test services/push"
  node --test services/push/worker.test.mjs
fi

# 改动落在哪些 Go 包：文件所在目录往上找到第一个有 Go 文件的目录
# （内嵌的 json/js/html 改了，也算所在包改了）。
pkgs=""
e2e_changed=0
while read -r f; do
  case "$f" in
    e2e/*) e2e_changed=1; continue ;;
    internal/*|cmd/*|tools/*) ;;
    *) continue ;;
  esac
  d=$(dirname "$f")
  while [ "$d" != "." ] && ! ls "$d"/*.go >/dev/null 2>&1; do
    d=$(dirname "$d")
  done
  [ "$d" != "." ] && pkgs="$pkgs ./$d"
done <<<"$changed"
pkgs=$(printf '%s\n' $pkgs | sort -u | tr '\n' ' ')

go_mod_changed=0
printf '%s\n' "$changed" | grep -qE '^go\.(mod|sum)$' && go_mod_changed=1

if [ -z "${pkgs// /}" ] && [ "$e2e_changed" = 0 ] && [ "$go_mod_changed" = 0 ]; then
  echo "precheck: 没有改到 Go 代码，跳过"
  exit 0
fi

# 2. 三个平台都能编译（本机多半是 macOS，CI 还要编 Linux 和 Windows）。
step "go build（本机、linux、windows）"
go build ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...

# 3. 词条：界面文案改了，词库要跟上。
if printf '%s\n' "$changed" | grep -qE '^internal/(shell|i18n)/|^tools/i18n/'; then
  step "i18n check"
  go run ./tools/i18n check
fi

# 4. 代码写法：写文件走 fsutil、core 不依赖界面、新的 time.Sleep 写理由。
if printf '%s\n' "$changed" | grep -qE '^(internal|cmd)/.*\.go$|^tools/codelint/'; then
  step "codelint"
  go run ./tools/codelint
fi

if [ "$go_mod_changed" = 1 ]; then
  step "go.mod 改了，vet 全部"
  go vet ./...
fi

if [ -n "${pkgs// /}" ]; then
  if [ "$with_deps" = 1 ]; then
    # 加上本模块里 import 了这些包的包。
    targets=$(go list $pkgs | tr '\n' ' ')
    deps=$(go list -f '{{.ImportPath}} {{join .Deps " "}} {{join .TestImports " "}} {{join .XTestImports " "}}' ./internal/... ./cmd/... ./tools/... |
      awk -v t="$targets" 'BEGIN{n=split(t,a," "); for(i=1;i<=n;i++) want[a[i]]=1}
        { for(i=2;i<=NF;i++) if($i in want){print $1; break} }')
    pkgs=$(printf '%s\n' $pkgs $(printf '%s\n' $deps | sed "s|^$module|.|") | sort -u | tr '\n' ' ')
  fi
  step "go vet $pkgs"
  go vet $pkgs
  step "go test $pkgs"
  go test -count=1 $pkgs
fi

if [ "$e2e_changed" = 1 ]; then
  step "e2e 改了：vet -tags e2e（e2e 本身交给 CI）"
  go vet -tags e2e ./e2e/
fi

printf '\nprecheck 通过（%ss）\n' $(( $(date +%s) - started ))
