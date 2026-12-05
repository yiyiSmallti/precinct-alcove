# 开发

- Go 1.27+（`go.mod` 锁定；MyGo 需要）。纯 Go，`CGO_ENABLED=0` 交叉编译 Windows。
- e2e 需要 Node 24、pnpm 与锁定版本的 dsh：

```sh
mkdir -p /tmp/dsh && cd /tmp/dsh && npm init -y && npm i @deepseek-ai/dsh@0.2.1-rc.5
ALCOVE_E2E_NODE=$(command -v node) \
ALCOVE_E2E_DSH=/tmp/dsh/node_modules/@deepseek-ai/dsh/lib/bin.js \
go test -tags e2e ./e2e/ -count=1 -v
```

报告写到 `e2e/report/*.md`，CI 每次运行都作为构件上传。

Windows 上 `TEMP` 常是 8.3 短名（`C:\Users\ADMINI~1\...`），Node 报的模块路径是长名，dsh 按路径前缀比对时对不上，插件的 peer 包（`@deepseek-ai/*`）解析失败（`ERR_MODULE_NOT_FOUND`）。e2e 的临时根目录因此取 `TEMP` 的长名（`filepath.EvalSymlinks`）；在别处手动跑 dsh 时，也把 `TMP`/`TEMP` 设成长路径。

`TestDaily`（Dovetail D2：daily 插件在真核心与 dsh 里跑通）要一个打好的 `@precinct/daily` 包，没设就跳过，CI 不跑它（约 2.5 分钟，含一个两分钟的提醒）。在 precinct-dovetail 里构建：

```sh
plugins/alcove/daily/build.sh && go run ./registry/cli pack -o /tmp/daily plugins/alcove/daily
DOVETAIL_DAILY_TGZ=$(ls /tmp/daily/precinct-daily-*.tgz) go test -tags e2e -run TestDaily ./e2e/ -count=1 -v   # 加上面两个变量
```

`DAILY_E2E_MODEL_LOG=<文件>` 把每次发给假模型的请求按行记下，排查脚本化回合时用。

`TestPreview`（插件预览：bridge 给别的插件的 `alcoveHost` 服务、`alcove.previews` 声明、点文件开预览、预览页拉住运行时）用测试里现写的假预览插件，可能失败的方式列在 `e2e/preview_test.go` 开头，逐条对应步骤。设了 `ALCOVE_E2E_QUIRE`（Quire 仓库的 `plugin` 目录）时，最后再装上真实的 Quire 走一遍安装、登记和打开，没设就跳过这一步，CI 不跑它。`TestPreviewClick` 不开窗口地驱动界面代码，在「文件」里点文件。

```sh
ALCOVE_E2E_QUIRE=/path/to/quire/plugin go test -tags e2e -run TestPreview ./e2e/ -count=1 -v   # 加上面两个变量
```

## 生成旧 dsh 续聊种子

在仍内置 dsh 的版本上，从仓库根目录运行。输出目录须为空或尚未创建。

```sh
ALCOVE_E2E_NODE=$(command -v node) \
ALCOVE_E2E_DSH=/tmp/dsh/node_modules/@deepseek-ai/dsh/lib/bin.js \
ALCOVE_E2E_SEED_OUT=/tmp/alcove-legacy-seed \
go test -tags e2e ./e2e/ -run '^TestSeedLegacyDSH$' -count=1 -v
```

保留整个目录并在原路径续测，工作区记录使用绝对路径。`data/` 是交给新版本的 Alcove 数据目录。`manifest.json` 记录工作区、任务和会话 ID、首轮提问与回复及已安装的 bridge 版本。续测时需配置新的假模型端点，生成时的端点随测试退出而关闭。

# 打包

在 Mac 上（`.app`、签名与 `.dmg` 需要 macOS；Windows 安装包另需 NSIS：`brew install makensis`，Linux 上 `apt install nsis` 也能打 Windows 安装包。Homebrew 的 makensis 3.13 在开发机上连空脚本都会崩，这时用 `installer/build-windows.sh`：运行时和预装插件在本机备好（签名密钥在这里），只把 `mygo build` 放进 Linux 容器跑，需要一个能跑 Linux 容器的 docker，比如 colima。2026-11-17 这样打出的安装包 85.5 MB，装好后约 310 MB，瘦身前是 120 MB 和 852 MB）：

```sh
installer/build.sh                    # macOS arm64 与 amd64 各一个 .app/.dmg + Windows x64 安装包，产物在 build/
installer/build.sh darwin-arm64       # 只打一个平台
ALCOVE_RESTAGE=0 installer/build.sh   # 复用已备好的运行时
ALCOVE_SIGN="Apple Development: …" installer/build.sh   # 用固定证书签名，不用 ad hoc
```

本机自用的构建建议设 `ALCOVE_SIGN`（`security find-identity -v -p codesigning` 列出可用证书）。ad hoc 签名按哈希认应用，每次重新构建在钥匙串看来都是新应用，启动读凭据时会再要登录密码；用证书签名后重新构建也沿用已授予的访问。

`installer/stage-runtime.sh` 把随包运行时（Node 24 官方构建，按 SHASUMS256 校验；锁版本的 dsh 与 pnpm；Index；Alcove 直接依赖的 pi-ai 1.8.0；pnpm 垫片；bridge 包）放进 `resources/`，`mygo build` 再把它装进应用的资源目录（Windows 在 exe 旁，macOS 在 `Contents/Resources`）。npm 按目标平台装原生可选包，不跑安装脚本（它们会为构建机编译）。每个平台一份，放 `resources/<平台>/runtime`，约 300 MB，不进仓库。为了体积（通用版 `.app` 1170 MB、`.dmg` 256 MB，现在 arm64 为 308 MB、60 MB，amd64 为 315 MB、80 MB）：

`runtime/index/` 与 `runtime/node_modules/` 同级，后者直接安装 `@earendil-works/pi-ai@1.8.0`（本期与 `dsh@0.2.1-rc.5` 当前解析出的版本一致）。Index 和模型目录读取该目录，不从 dsh 入口推导；开发时可设 `ALCOVE_RUNTIME_MODULES`，未设置且没有暂存目录时使用 Index 源码旁的 `node_modules`。无 dsh 的个人工作区默认使用 Index，插件安装本期仍需 dsh。

- macOS 不打通用版，arm64 与 amd64 各一个包，各自只带本 CPU 的 node 与原生包。
- dsh 的子包把 zod 锁死在一个版本，npm `overrides` 让全树共用这一份，否则每个子包各装一份（约 310 MB）；升级 dsh 时跟着改 `ZOD_VERSION`。
- `prune` 删掉运行时不加载的东西：sourcemap、类型声明、README 与 CHANGELOG、别的平台的预编译文件，以及 sdk profile 之外的实验插件用的语音识别引擎（sherpa-onnx）与 inspector。
- `untelemetry` 去掉 dsh 的遥测：删掉 llm-deepseek 每次请求带的匿名用户 ID 头（`x-deepseek-harness-user-id`，dsh 没有开关），以及 OTLP 上报与 OpenTelemetry、产品分析、消息与会话反馈、模型请求附带会话日志、插件包清单这些包。升级 dsh 后头部位置变了会让构建失败。bridge 的 `cordis.patch.yml` 同时把这几行插件关掉，Alcove 启动 dsh 时还设了 `DSH_TELEMETRY_DISABLED=1`。
- 不带 LibreOffice Kit 的引擎（单个 CPU 约 150 MB）。dsh 的 Office skill 在任务第一次要转换 Office 文档时问用户，同意后用随包的 node 与 pnpm 把引擎装进任务目录（约 20 秒）。没有网络或 npm 源时这项不可用，内网要配 npm 镜像。

配置在 `mygo.json`：`alcove://` 链接注册（`urlSchemes`）、macOS 13+、随包 node 的 JIT entitlement（`installer/node.entitlements.plist`）。

还差用户提供的部分，到位后加进 `mygo.json`：

- macOS 签名公证：`macos.signingIdentity` 填 `Developer ID Application: … (QHNTJ2FBJY)`，`macos.notarize.keychainProfile` 填 `xcrun notarytool store-credentials` 存的配置名。没有时为临时签名，只能在构建它的 Mac 上运行。
- Windows 代码签名：`windows.certificate`（.pfx，口令在 `MYGO_WINDOWS_CERTIFICATE_PASSWORD`）。
- 自动更新已配置：`updates` 指向本仓库 `yiyiSmallti/precinct-alcove`（0.1.6 起；0.1.1–0.1.5 指向 `yiyiSmallti/alcove-releases`，见下文过渡期），公钥写在 `mygo.json`。私钥是 `go tool mygo keygen` 在发布机上生成的 `~/Library/Application Support/mygo/update-keys/mygo-update.key`，不进仓库，另存一份到密码管理器；丢了它，已装的应用就再也收不到更新。`installer/build.sh` 自动读这个文件（或 `MYGO_UPDATER_PRIVATE_KEY`）。

发一个版本：改 `mygo.json` 的 `version`，在 `CHANGELOG.md` 加同名的 `## <版本>` 一节（即更新窗口里的说明），然后

```sh
ALCOVE_SIGN="Apple Development: …" ALCOVE_UPLOAD=1 installer/build.sh darwin-arm64 darwin-amd64
gh release edit v<版本> --repo yiyiSmallti/precinct-alcove --draft=false
installer/mirror-legacy.sh <版本>
```

上传的是草稿，发布后成为本仓库的 latest，已装的应用下次检查就能看到；所以本仓库不要发别的 release，否则它会顶掉 latest，应用读不到更新清单。Windows 安装包走 `installer/build-windows.sh`，还没接上传，打完用 `gh release upload` 把 `alcove-setup-<版本>-amd64.exe` 和它的 `.sha256` 传进同一个草稿，再发布。

过渡期：0.1.1–0.1.5 只会去 `yiyiSmallti/alcove-releases` 找更新。`installer/mirror-legacy.sh` 把本仓库已发布的版本（含更新清单）原样复制到那里并发布；清单里的下载地址指向本仓库，老版本照它升级后就改从本仓库检查更新。必须先发布本仓库的版本再运行它，草稿里的文件匿名下载不到。差量包按本仓库已发布的清单生成，0.1.6 是这里的第一版，没有差量包，0.1.7 起恢复。等装着 0.1.5 及更早版本的用户很少了，就停止镜像。

应用内更新（A5）：启动时与每 24 小时检查一次，设置页"更新"可手动检查、看更新说明、下载安装（有差量包时只下差量）并重启。"更新源"填企业镜像的 https 目录（放一份发布文件的拷贝）后，清单与文件都从镜像取，但仍须是同一把密钥签的包。
