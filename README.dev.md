# 开发

Go 1.27+（版本见 `go.mod`）。纯 Go，Windows 交叉编译使用 `CGO_ENABLED=0`。

## 推送前检查

`tools/precheck.sh` 对比 `origin/main`（含未提交的改动），在本机做 CI 里最容易挂的那部分：改动的 Go 文件跑 gofmt；本机、Linux、Windows 三个平台编译；界面文案改了就跑 `go run ./tools/i18n check`；改了 Go 代码就跑 `go run ./tools/codelint`（写文件走 `fsutil`，`internal/core` 不依赖界面，新的 `time.Sleep` 用 `// sleep: <理由>` 写明原因）；改动涉及的包跑 `go vet` 和 `go test`；改到 `mobile/AlcoveKit` 或 `mobile/ios` 且本机是装了 Swift 的 Mac 就跑 `swift test`，改到 `services/push` 且装了 Node 就跑它的测试。改到 `e2e/` 只做 `go vet -tags e2e`。加 `--deps` 会把依赖这些包的包一起测，慢很多。想每次 `git push` 前自动跑，执行 `git config core.hooksPath .githooks`；临时跳过用 `git push --no-verify`。

Linux 沙盒、Windows 终端、组织版和 macOS 的 dsh 套件本机跑不全，仍由 CI 负责。CI 的单元测试分成 `internal/shell`、`internal/app` 和其余三份并行，哪份时好时坏只重跑那一份。

## Index 端到端测试

从 Alcove 仓库根目录执行，需要 Node 24 和旁边的 Index 源码。下面用临时目录安装 Index 依赖和 Alcove 锁定的 pi-ai。

```sh
export ALCOVE_E2E_NODE=$(command -v node)
export ALCOVE_E2E_INDEX_BIN="$(cd ../precinct-index && pwd)/bin.js"
index_modules=$(mktemp -d)
deps=$("$ALCOVE_E2E_NODE" -p 'Object.entries(require(process.argv[1]).dependencies || {}).map(([k,v]) => k + "@" + v).join(" ")' "$(dirname "$ALCOVE_E2E_INDEX_BIN")/package.json")
npm install --prefix "$index_modules" --no-audit --no-fund @earendil-works/pi-ai@1.8.0 playwright-core@1.66.1 $deps
export ALCOVE_RUNTIME_MODULES="$index_modules/node_modules"
go test -tags e2e ./e2e -count=1 -v
```

隔离任务的 `render_html` 通过宿主调用本机 Chrome、Edge 或 Chromium。浏览器进程仅供当前任务复用，空闲 15 秒或任务运行时结束后回收。每张截图都使用新的浏览上下文，页面只能加载当前任务内的资源。macOS 装有上述浏览器时，可用下面的命令检查页面交互、跨任务隔离和两个独立任务的截图。

```sh
ALCOVE_TEST_TASK_BROWSER=1 go test -tags e2e ./internal/taskbrowser ./internal/app -run '^(TestBrowser|TestWarmBrowser|TestConcurrentBrowsers|TestBrowserIdleRetirement|TestWorkspaceBoundary|TestDailyFreshBotIndex)$' -count=1 -v
```

各场景的报告写入 `e2e/report/`。Daily 测试需要 Dovetail 的 `plugins/alcove/daily/build.sh` 产出的 `precinct-daily-<版本>.tgz`，通过 `DOVETAIL_DAILY_TGZ` 指定。`DAILY_E2E_MODEL_LOG=<文件>` 可记录假模型的请求。

在设置好上述 Index 变量后，用以下入口复跑个人版和组织版。`e2e/personal.sh` 在 Linux 网络命名空间内抓包，核对 Index 运行期间的流量只到达假模型端点。macOS 执行同一业务链路，报告中的抓包步骤为跳过。组织版还需要完成 `npm ci` 的 Cloister 源码、Gatehouse 源码和能创建测试库的 PostgreSQL。Linux CI 通过 `ALCOVE_E2E_SANDBOX=1` 使用真实 containerd 沙盒。

```sh
DOVETAIL_DIR=/path/to/precinct-dovetail bash e2e/personal.sh
DOVETAIL_DIR=/path/to/precinct-dovetail \
CLOISTER_DIR=/path/to/precinct-cloister \
GATEHOUSE_DIR=/path/to/precinct-gatehouse \
DATABASE_URL=postgres://postgres@127.0.0.1:54329/postgres \
bash e2e/org.sh
```

## dsh 兼容套件

在 macOS 上，沿用上述 Index 环境。将带 dsh provider 的 `precinct-runtimes` 与其 `go.mod` 指定的 Dovetail SDK 检出放在相邻目录。当前 replace 路径要求 SDK 目录名为 `precinct-dovetail-runtimes`，对应版本见 runtimes 的 CI。

```sh
PRECINCT_RUNTIMES_DIR="$(cd ../precinct-runtimes && pwd)" bash e2e/dsh.sh
```

脚本构建 pi、codex、dsh 的 tgz 和对应 macOS 架构的 dsh 归档，解包后生成运行该归档的本机命令。随后从 `841ae3e` 的临时 worktree 生成旧会话，运行 `go test -tags 'e2e dsh'` 并检查两条升级验收均通过。CI 用 `ALCOVE_E2E_DSH_SHARD` 把它分成 `slow` 和 `rest` 两份并行跑，不设就全跑。可设置 `ALCOVE_E2E_LEGACY_SEED` 复用一份已生成的种子。工作区路径必须与生成时相同。测试复制 `data/`，沿用种子登记的工作区绝对路径。

已有构件时也可用下面的命令。插件文件保持 npm pack 生成的原名，`ALCOVE_E2E_DSH_COMMAND` 要指向可执行文件。

```sh
ALCOVE_E2E_DSH_PLUGIN=/path/to/precinct-dsh-0.1.0.tgz \
ALCOVE_E2E_PI_PLUGIN=/path/to/precinct-pi-0.2.0.tgz \
ALCOVE_E2E_CODEX_PLUGIN=/path/to/precinct-codex-0.2.0.tgz \
ALCOVE_E2E_DSH_COMMAND=/path/to/dsh-command \
ALCOVE_E2E_LEGACY_SEED=/path/to/legacy-seed \
go test -tags 'e2e dsh' ./e2e -count=1 -v
```

预览套件中的 `TestPreviewClick` 测试文件面板点击，`TestPreviewDSH` 测试 bridge 的 `alcoveHost` 接口。后者可设置 `ALCOVE_E2E_QUIRE` 指向 Quire 仓库的 `plugin` 目录，追加真实插件的安装、登记和打开验证。

手机端有两条 e2e，都只在 macOS 上运行：`TestMobileClient` 需要 `ALCOVE_E2E_MOBILE_PROBE`，`TestMobileAppUI` 需要 `ALCOVE_E2E_IOS_DEVICE` 和完整的 Xcode。做法见 `mobile/README.md`。

# 打包

在 Mac 上（`.app`、签名与 `.dmg` 需要 macOS；Windows 安装包另需 NSIS：`brew install makensis`，Linux 上 `apt install nsis` 也能打 Windows 安装包。Homebrew 的 makensis 3.13 在开发机上连空脚本都会崩，这时用 `installer/build-windows.sh`：运行时和预装插件在本机备好（签名密钥在这里），只把 `mygo build` 放进 Linux 容器跑，需要一个能跑 Linux 容器的 docker，比如 colima）：

```sh
installer/build.sh                    # macOS arm64 与 amd64 各一个 .app/.dmg + Windows x64 安装包，产物在 build/
installer/build.sh darwin-arm64       # 只打一个平台
ALCOVE_RESTAGE=0 installer/build.sh   # 复用已备好的运行时
ALCOVE_SIGN="Apple Development: …" installer/build.sh   # 用固定证书签名，不用 ad hoc
```

本机自用的构建建议设 `ALCOVE_SIGN`（`security find-identity -v -p codesigning` 列出可用证书）。ad hoc 签名按哈希认应用，每次重新构建在钥匙串看来都是新应用，启动读凭据时会再要登录密码；用证书签名后重新构建也沿用已授予的访问。

每个平台的运行时位于 `resources/<平台>/runtime/`。执行 `installer/stage-runtime.sh` 时，脚本校验官方 Node 24 归档的 SHA-256，把 Index 复制到 `index/`，并按目标平台将 `@earendil-works/pi-ai@1.8.0`、`playwright-core` 和 Index 的依赖安装到 `node_modules/`。可用 `PRECINCT_INDEX_DIR` 指定 Index 源码，默认取相邻的 `../precinct-index`。开发时可用 `ALCOVE_RUNTIME_MODULES` 指定运行时依赖目录。

`installer/stage-plugins.sh` 从 `DOVETAIL_DIR` 构建 dovetail、daily、cloister，从 `RUNTIMES_DIR` 构建 pi、codex、dsh，从 `PSTACK_DIR` 打包 pstack（Mason 的编码方法；没有上游检出时按 `upstream.json` 拉取固定提交）。三者默认取相邻的 `../precinct-dovetail`、`../precinct-runtimes` 和 `../precinct-pstack`。七个 tgz 使用同一把第一方私钥签名，随各自的 `.tgz.sig` 放入 `runtime/plugins/`。macOS 和 Windows 版里的包由 `tools/pluginpack` 重新封装：只留本系统的边车，内容不压缩（外层仍是 gzip）。压缩过的包改一行就几乎全变，增量更新包会因此带上整个插件；安装包和归档自己会压缩，下载不会变大。用 Developer ID 签名并设了 `ALCOVE_PLUGIN_CACHE=<目录>` 时，构建出来和上次一样的插件沿用上次签好的包：签名带时间戳，重签一次包就几乎全变，macOS 增量更新包原先 48 MB 里有 45 MB 是这样来的。发版的 macOS 构建用 Actions 缓存保存这个目录。dsh 插件只带适配器、边车和 bridge，首次使用时可下载校验后的 dsh 本体或选择已安装的本机命令。

mygo 打出的 `.dmg` 窗口是白底，所以 `installer/build.sh` 让 mygo 跳过 `.dmg`（`-skip-dmg`），再用 `installer/dmg/relayout.sh` 从 `build/<平台>/Alcove.app` 按 `installer/dmg/settings.py` 打 `.dmg`：背景是 `installer/dmg/background.tiff`（改 `background.html` 后跑 `installer/dmg/render-background.sh` 重新渲染，需要 Chrome 和 `site/` 的依赖），应用本身和签名不动，SHA-256 写进 `build/SHA256SUMS`。用到的 dmgbuild 由 `installer/dmg/make.sh` 装在 `~/.cache/alcove-dmgbuild`。`ALCOVE_UPLOAD=1` 时 mygo 在打包中就上传，仍由 mygo 打 `.dmg`，保留它的窗口。

增量更新包（`mygo.json` 的 `updates.deltas`）只给最近 2 个版本做：每个旧版本要下载它的完整包再逐个文件做 bsdiff，在 CI 上一个要 1.5–2.5 分钟；更旧的版本下载完整包。

`mygo build` 将资源装入 macOS 应用的 `Contents/Resources` 或 Windows exe 旁。macOS arm64 和 amd64 分别打包。运行 `installer/check-no-dsh.sh` 可检查各平台暂存目录中是否残留 dsh 依赖、pnpm 或旧 bridge 包。

配置在 `mygo.json`：`alcove://` 链接注册（`urlSchemes`）、macOS 13+、随包 node 的 JIT entitlement（`installer/node.entitlements.plist`）。

还差用户提供的部分，到位后加进 `mygo.json`：

- macOS 签名公证：`ALCOVE_SIGN` 设为 `Developer ID Application: chendetai liu (48MNNLZ7C3)`，再给出公证凭据，`installer/build.sh` 就在打包后用 `installer/notarize.sh` 公证并 staple `.app` 和 `.dmg`，任何 Mac 打开都不再提示。本机用 `xcrun notarytool store-credentials alcove-notary --apple-id <团队里的 Apple ID> --team-id 48MNNLZ7C3` 存一次 App 专用密码，之后设 `ALCOVE_NOTARY_PROFILE=alcove-notary`；CI 用 `ALCOVE_NOTARY_APPLE_ID` 与 `ALCOVE_NOTARY_PASSWORD`。公证和 mygo 做增量更新包同时进行（`installer/notarize-ahead.sh`）：应用一签好名就复制一份去公证、打 `.dmg`，等增量包做完再放回 `build/<平台>`。公证一般几分钟，团队第一次可能要半小时以上。`ALCOVE_UPLOAD=1` 时 mygo 自己打 `.dmg`，不能公证。没有 `ALCOVE_SIGN` 时为临时签名，只能在构建它的 Mac 上运行；Apple Development 证书签的只能在开发机上打开。
- Windows 代码签名：`windows.certificate`（.pfx，口令在 `MYGO_WINDOWS_CERTIFICATE_PASSWORD`）。
- 自动更新已配置：`updates` 指向本仓库 `yiyiSmallti/precinct-alcove`（0.1.6 起；0.1.1–0.1.5 指向 `yiyiSmallti/alcove-releases`，见下文过渡期），公钥写在 `mygo.json`。私钥是 `go tool mygo keygen` 在发布机上生成的 `~/Library/Application Support/mygo/update-keys/mygo-update.key`，不进仓库，另存一份到密码管理器；丢了它，已装的应用就再也收不到更新。`installer/build.sh` 自动读这个文件（或 `MYGO_UPDATER_PRIVATE_KEY`）。

发一个版本：不用做什么，合并到 `main` 就发。每次 `main` 有推送，`.github/workflows/release.yml` 跑 `.github/scripts/auto-release.sh`：上个版本之后有进安装包的改动（`e2e/`、`docs/`、`invariants/`、`mobile/ios/`、`mobile/AlcoveKit/`、`mobile/android/test/`、移动端文档、`site/`、`changes/`、`.github/`、`*_test.go` 和根目录的 Markdown 不算），就把修订号加一，在 `main` 上提交 `Release Alcove <版本>`（改 `mygo.json` 的 `version`，把 `changes/*.md` 并成 `CHANGELOG.md` 的 `## <版本>` 一节，即更新窗口里的说明），打 `v<版本>` 并接着发布；没有就什么都不做。发版期间又合并的，等这次发完再一起发。用户能感知的改动在 PR 里加一个 `changes/*.md`，写法见 `changes/README.md`；一次发版里一条都没有时，说明用合并的 PR 标题代替。

要发次版本、主版本或预发布，就在 PR 里把 `mygo.json` 的 `version` 改成它（可以同时在 `CHANGELOG.md` 写好 `## <版本>` 一节），合并后按这个版本发。当前版本打了 tag 却没发布成功时，自动发版会报错停下：重跑那次发布里失败的 job；或者删掉这个 tag（比如修复要另提 PR 时），下次 `main` 有推送就用最新的 `main` 重新发这个版本。手动推 tag 也仍然可以：

```sh
git tag v<版本> origin/main && git push origin v<版本>
```

`.github/scripts/auto-release-test.sh` 在临时的仓库副本里把这些情况各跑一遍（只读查本仓库的 Release 和 PR 标题，只推到临时副本）；改了 `auto-release.sh` 就跑它。手动运行 `release.yml`（`gh workflow run release.yml --ref <分支>`）会打印现在合并会发什么，再照常试打包，不碰 `main` 和 Release。

`.github/workflows/release.yml` 接手其余的事：核对 tag 在 `main` 上、与 `mygo.json` 和 `CHANGELOG.md` 一致；在 macOS 上用 Developer ID 签名、公证，打两个 `.dmg` 与差量包、签更新清单，传进草稿；在 Linux 上用 NSIS 打 Windows 安装包传进同一个草稿；在 Linux 上用 `installer/build-linux-host.sh` 打 amd64、arm64 两个无窗口宿主包（用法见 `docs/host.md`），同样预装七个第一方插件（`installer/linux-plugins.sh` 换上 Linux 边车），并用更新私钥签出 `.sig`（`cmd/sign-host`），某个宿主包没打成时，桌面版照常发布，只是这一版少这个包（发布记录里有警告，手动试打包则会直接失败）；对照 `SHA256SUMS` 核对全部文件后发布；最后跑 `installer/mirror-legacy.sh` 镜像到老仓库。带 `-` 的版本（`0.2.0-rc.1`）发成预发布，不镜像。用到的 Secrets 见 workflow 文件开头：更新私钥 `MYGO_UPDATER_PRIVATE_KEY`、第一方插件私钥 `PRECINCT_SIGNING_KEY`、Developer ID 签名证书 `ALCOVE_SIGN_P12` 与其密码、公证用的 `ALCOVE_NOTARY_APPLE_ID` 与 App 专用密码 `ALCOVE_NOTARY_PASSWORD`、能写 `alcove-releases` 的 `ALCOVE_RELEASES_TOKEN`。

iPhone 端不跟桌面版本走：改了 `mobile/ios` 等的合并由 `.github/workflows/testflight.yml` 发到 TestFlight，见 `mobile/README.md`「发 TestFlight」。Android 预览版随电脑版发布。每次稳定版发布后，`android-production.yml` 会用同一提交、版本和应用内容生成 Android 正式版草稿。支持受限环境签名或本机一次性签名。签名验证成功后，流水线发布独立的 `alcovego-android-v<版本>`、通知官网更新。两个升级渠道保持独立，见 [Android 发布流程](mobile/android/README.md#跟随电脑版发布)。

电脑版发布后成为本仓库的 latest，已装的应用下次检查就能看到。Android 正式版独立发布时必须指定 `--latest=false`，避免替换电脑版更新清单。本机的 `ALCOVE_UPLOAD=1 installer/build.sh` 与 `installer/build-windows.sh` 仍可用来试打包，正式版本只走 CI。

过渡期：0.1.1–0.1.5 只会去 `yiyiSmallti/alcove-releases` 找更新。`installer/mirror-legacy.sh` 把本仓库已发布的版本（含更新清单）原样复制到那里并发布；清单里的下载地址指向本仓库，老版本照它升级后就改从本仓库检查更新。必须先发布本仓库的版本再运行它，草稿里的文件匿名下载不到。差量包按本仓库已发布的清单生成，0.1.6 是这里的第一版，没有差量包，0.1.7 起恢复。等装着 0.1.5 及更早版本的用户很少了，就停止镜像。

应用内更新（A5）：启动时与每 24 小时检查一次，设置页"更新"可手动检查、看更新说明、下载安装（有差量包时只下差量）并重启。"更新源"填企业镜像的 https 目录（放一份发布文件的拷贝）后，清单与文件都从镜像取，但仍须是同一把密钥签的包。Linux 宿主包也一样，镜像要连 `.sig` 一起拷。
