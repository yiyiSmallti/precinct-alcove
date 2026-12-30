# Alcove 首期执行 Spec

版本 0.2 · 对应 PRD 0.2（macOS 纳入首期）

ADE 增量（2026-12-02，草稿）：按 [ADR 0008](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0008-three-tiers-and-alcove-as-ade.md)，3.1、3.2 加了标"ADE 增量"的条目，新增 3.4「任务面板」，4 加了 M6，6 补了风险。这些已在 0.1.7 实现，各块完成情况与余项见 4 的 M6；正文其余部分描述现有代码。

## 1. 技术栈

- Go 1.27+（MyGo v0.7.x 的要求），MyGo（原生模式；`internal/ui/webview` 作为页面级回退）。纯 Go，无 cgo。
- dsh 运行时：Node 24 LTS 便携版 + `@deepseek-ai/dsh`（锁版本）+ `dsh-base` + `dsh-sdk-app` + pnpm（`dsh plugin` 调用 PATH 上的 `pnpm`，Alcove 拉起 dsh 时把随包 pnpm 放进 PATH），随包。
- 平台：Windows 10+ x64；macOS 13+，arm64 与 amd64 各打一个包（`mygo build -platform darwin/arm64,darwin/amd64`，各自只带本 CPU 的 node 与原生包；通用版要多带一份，约 320 MB）。CI 每个 PR 交叉编译两个平台；macOS e2e 不进每次 CI（macOS runner 分钟数贵 10 倍），在 Mac 基线机上发版前跑。
- 构建：`installer/build.sh`（备运行时 + `mygo build`，配置在 `mygo.json`）。Windows x64：NSIS 安装包，装到 `%LOCALAPPDATA%\Programs\Alcove`（用户可写，才能自更新）。macOS：`Alcove.app`（`Contents/Resources/runtime` 下放 Node、dsh 与 pnpm），Developer ID 签名、hardened runtime，`notarytool` 公证并 staple，装进 `.dmg`。随包 Node 需要 `com.apple.security.cs.allow-jit` 与 `allow-unsigned-executable-memory` 两项 entitlement（`installer/node.entitlements.plist`，经 `macos.helperEntitlements`），否则 V8 起不来。MyGo 的签名增量更新两平台通用。
- 存储（下文的 `<数据目录>`）：Windows `%LOCALAPPDATA%\Alcove\`，macOS `~/Library/Application Support/Alcove/`。其下 `identity.json`、`workspaces.json`、`settings.json`、`plugins/`、`logs/`；dsh home 在 `<数据目录>/dsh/`，每工作区 profile 在 `dsh/profiles/ws-<id>/`。
- 本机 IPC 端点（桥接、daily-tools 宿主等回连）：Windows 命名管道；macOS 用 Unix 套接字，放在 `$TMPDIR/alcove-<短随机名>.sock`，不放 `<数据目录>`（macOS 的套接字路径上限 104 字节，`~/Library/Application Support/...` 容易超）。
- 凭据：经 MyGo `Secrets` 存系统凭据库：Windows Credential Manager，macOS 登录钥匙串（服务名 `Alcove`）。只存 key；其余配置明文 JSON。

## 2. 模块

```
cmd/alcove                 入口：找随包运行时（应用资源目录下 runtime/：Windows 在 exe 旁，macOS 为 Contents/Resources/runtime；go run 时为 resources/<平台>/runtime；开发时 ALCOVE_NODE/ALCOVE_DSH/ALCOVE_TOOLDIR/ALCOVE_BRIDGE_TGZ 覆盖），版本取 mygo.json 的 version，装配 app 与窗口；单实例锁（第二次启动只把窗口调出来）；alcove:// 链接（安装时注册，启动链接与之后的链接都经 App.OnOpenURL）等边车起来后转给持 deep_link 的插件；日志写 logs/alcove.log（超 5 MB 启动时轮转），Go 崩溃报告写 logs/crash.log
internal/shell             MyGo 原生视图（已实现）：以 Bot 列表为主的侧栏（任务折叠在底部，其余页面在「更多页面」菜单）、对话视图、审批卡、提问表单、凭据与模型设置；插件页（从文件安装：计划、问题、确认；卸载二次确认；边车状态、最后错误与 stderr 尾部、重新启动）；插件详情页渲染 settings_page；侧栏渲染 sidebar_item；持 inbox 的插件各有一个对话视图（消息、卡片、card 贡献、输入未送达标记与重发）。兼作审批应答方、边车 UI 接收方与 inbox。状态在 Shell 里，视图在 mu 下构建，外部事件经 Post 进 UI 线程；ui.Tester 无头测试
cmd/alcove/tray.go         常驻：装有 background 插件时出现托盘（Windows）/ 菜单栏（macOS）图标，关窗口只隐藏，菜单"打开 Alcove""退出 Alcove"；卸掉最后一个 background 插件即撤图标、关窗口即退出
internal/agents            Agent 页（设置 → Agent）：常见编程 Agent 的目录（命令、包管理器与包名、首条消息怎么上命令行）、按登录 shell 的 PATH 检测与取版本、经包管理器安装/更新/卸载、「切换 Agent 继续」的交接说明（见 3.5）
internal/shell/runtimes.go  运行时面板（设置 → 运行时）：运行中的运行时（工作区的与插件拉起的），各显示运行中/空闲与空闲退出时间；钉住（按 profile 与目录记住，重启后仍钉住，直到取消或退出 Alcove）；停止（正在跑任务的要点两次），会话下次发消息时续上
internal/app/remote_desktop.go 操作另一台电脑（协议在 internal/mesh/desktop.go，界面在 internal/shell/remote_desktop.go、remote_reconnect.go、remote_attach.go）：开终端、传附件（分块，落在对方数据目录）、合并、删任务都在对方执行，只收 role full，合并与删除须带 confirmed；断线按 1 到 32 秒退避重连，补齐对话并续发排队消息，消息带进程代号与编号去重。进行中的对话由 internal/app/live_transcript.go 随运行时事件折叠并给事件编号，`remote.transcript.get` 带 live 时返回此刻的对话（含正在写的部分）和已包含到的编号（through），控制端据此接上推送的事件，不漏不重；没有窗口的 --host 由它在一轮结束时存档。旧版控制端不带 live，仍拿存档；旧版对方只有存档，控制端在这一轮结束后重读。对方快照没有 desktopEpoch 即旧版本：不提供附件，合并与删除提示先更新，发消息与开终端走旧方法
internal/app/web_client.go 网页客户端（设置 → 设备，默认关，只在本次运行有效）：每个本机与局域网 IPv4 地址一个 HTTPS 端口（临时自签证书，界面显示指纹），校验 Host、Origin 与来源网段；一次性配对码 10 分钟有效、错 8 次作废，登录 8 小时；可看任务（标出运行中）、进行中的对话、审批、提问与终端，写操作只给完全控制，动作是固定清单，不转发任意方法
internal/core/identity     本地身份、凭据引用、钥匙串读写
internal/core/workspace    工作区 CRUD、目录校验、每工作区 profile 名
internal/core/credentials  凭据记录（credentials.json，不含 key）+ 系统凭据库里的 key；拉起时 LaunchEnv 生成 provider 的环境变量；每条凭据可记一组可切换的模型（`models`，没选时用供应商的建议模型）。RemoteModels 用 key 向服务要模型列表（OpenAI 兼容 `GET {base}/models`、Anthropic `GET /v1/models`、Gemini `GET /models` 只留能 generateContent 的），地址取 pi-ai 目录里该路由的地址，凭据填了接口地址时用它；MiniMax 没有列表接口，只能手填。列表里给了上下文窗口的（`context_window`、`max_input_tokens`、Gemini 的 `inputTokenLimit` 等），按凭据和精确模型 ID 存进 `reportedContext`，优先于随包目录（网关可能把同一个模型 ID 开成不同窗口）；Alcove 启动时在后台刷新每条凭据，打开「管理模型」时也刷新，列表里的模型数存进 `reportedTotal`（设置里显示「共 N 个模型 · 已选 M 个」），请求失败保留上次的结果；只跟随同源重定向，不把 key 带到别的主机。对话框左下角的模型切换只列这些模型，只在个人工作区出现；切换改的是默认凭据与它的模型，下次发消息时空闲的运行时按新路由重启并续上会话，正在跑的运行时等跑完。每个模型可设上下文上限（`context`，按 token）。ChatGPT 账号返回的默认窗口和可选最大窗口分别记在 `reportedContext` 和 `reportedMaxContext`。选「自动」跟随默认窗口；选择较小值时按比例提前压缩，选择较大值时在账号上限内调整运行时窗口。刷新时保留用户选择，超过新上限的选择不生效。
internal/core/catalog      运行时对每个模型的认识：上下文窗口、dsh 接受的思考档位（读随包 pi-ai 的 providers/data/*.json，按 dsh-llm-pi-ai 的 getSupportedThinkingLevels 推出；DeepSeek 官方路由固定为 off/low/high/max）。输入框右上方的运行栏合并了模型与思考强度：点开后切换模型，思考强度用滑块在「服务商默认」和当前模型支持的档位之间调，控件样式在设置 › 外观里选（`Appearance.EffortStyle`：星核、流光或火星，档位越高粒子越多、越快，系统要求减少动态效果时粒子静止）；旁边的圆环显示任务上下文占用（相对窗口或上限，超过压缩点九成转黄）；设置里的档位当前模型不支持时不下发，用服务商默认。拉起时 App.tuning 把思考强度、压缩设置（`ALCOVE_COMPACTION`，compaction-basic 的 auto/thresholdRatio/retainRatio）和路由补丁（`ALCOVE_ROUTE_PATCH`：目录未收录的模型在该路由上声明为唯一模型；上下文选得比 pi-ai 目录窗口大时，用 modelOverrides 把窗口放大到所选值，最大为随包各目录对同一模型给出的最大窗口，如 gpt-6.1-sol 目录 272K、最大 1.05M）交给运行时；这些变化后空闲运行时在下次发送时重启。设置的「工具模型」（`Settings.ToolModel {credential, model}`）是插件引擎做后台活用的快模型，比如日常助手的闲时整理与学习：只在插件用个人凭据拉起的运行时生效（工作区与组织路由的运行时不带），App.toolRoute 把它作为 `ALCOVE_TOOL_MODEL`（`{provider, model}`）交给运行时，凭据不是默认那条时连同它的 key 等变量一起注入，目录未收录的模型并进同一个 `ALCOVE_ROUTE_PATCH`（一条路由要声明 `models` 时，这个运行时在该路由上用的模型全列上，放大的窗口写在条目里，因为 `models` 取代目录、且不能和 `modelOverrides` 同用）；一个运行时每个服务只有一个 key 变量（自定义接口只有一套 `ALCOVE_CUSTOM_*`），所以和默认凭据同服务、不同凭据的选不了（app.ToolConflict），默认凭据换了之后冲突的选择保留但不用，设置页会提示；它和它的凭据 id 都算进 tuning，改了（哪怕只换成同服务同模型的另一条凭据）空闲运行时重启
internal/core/paths        各平台数据目录与文件布局（ALCOVE_DATA_DIR 可覆盖）
internal/core/sched        调度核心：落盘的任务/运行/派发记录、依赖、准入、租约、重试与预算（接口见该目录 README）；日志在 <数据目录>/scheduler/tasks.log，`alcove --queue` 只读查看
internal/cli               `alcove <组> <动作>`：命令表（spec.go 是唯一来源，帮助、解析、`agent-context` 与控制服务都读它）、参数解析、输出、连接；装到 PATH（install*.go，先备份再改 shell 启动文件或用户 Path）；随包技能 alcove-cli 与 orchestration（skills/，装进 agent 的只是指路的 SKILL.md，正文由 `alcove skills get` 现取）。cmd/alcove 见到子命令就不开窗，Windows 经 .cmd 包一层让终端等它结束。命令在运行中的 Alcove 里执行：App 的本机控制服务（internal/app/control*.go）用 internal/hostipc 的套接字/命名管道，地址与令牌在 <数据目录>/control/endpoint.json（0600）；<数据目录>/control/alcove 是给 Alcove 拉起的 agent 用的命令，固定指向这个数据目录，经 `ALCOVE_CLI_COMMAND` 告诉它们。丢东西的命令必须带 `--yes`；同一个请求号重发不会执行两次
internal/app 编排          任意 agent 当主控（orchestration*.go、mailbox.go）。运行、任务、决策门、备注、消息都是 internal/core/sched 里的「记录」，一次派发是 `alcove.worker` 任务，别处没有状态；任务状态由这些推出。每秒一步：派发可以开始的、发现停下或退出的执行者、叫醒有新消息的空闲会话、做完 2 分钟后关终端（在自己的分支文件夹里的默认留着）。连续 3 次中途断掉的任务不再派，带 `--retry-of` 也一样，要有人设回就绪或在看板点「再派一次」。停掉、中断或运行已结束的执行者不会被未读消息叫醒，只有自己汇报过的才会。重派沿用上次的工作树设置。Index 执行者指定的模型存在 `tasks.Task.Model`，各用各的进程（`runtime.Key.Pick`）。上限在 settings.json 的 `orchestration{depth,workers}`，默认 4 层、8 个。agent 间消息只经 `Mailbox` 接口，`App.SetMailbox` 可换成跨设备的实现
internal/core/mailbox      agent 信箱与设备间的可靠链路：消息、回执、提问、等待，和派给别的设备的工作；先落盘再发，按序确认，按编号去重；一方的日志丢失或损坏时换新编号并补问对方接过的工作，查不到的按结果未知告诉派工方，不重做；日志在 <数据目录>/scheduler/mail.log（宿主一侧是 internal/app 的 mail.go、mailops.go、mailbox.go、mailtools.go，走 mesh 的 remote.mail.exchange）
internal/runtime           dsh 进程管理：拉起、就绪探测、JSON-RPC 客户端、空闲计时、停止；一个工作区一个进程
internal/runtime/events    dsh 事件 → UI 模型（已实现：用户消息、assistant/live-chunk 流式文本与推理、assistant/message 定稿、工具调用与结果、回合结束原因（出错带 dsh 给的原因；中止注明谁停的：用户、上级任务、会话关闭或插件 hook；对话里这一轮不算完成）、标题；assistant/message 的 usage 记为上下文占用（输入+缓存读写+输出，随快照保存）；按 seq 去重）；子代理：dsh 的 subagent 工具一启动子代理就返回（结果为 started subagent <id>），这条调用随后跟着子代理走：subagent.started 把子会话（及其子代理）挂到调用上，子会话的工具调用计入步数并显示正在做的事，subagent.finished 带回状态与回答；运行时退出或从记录恢复时仍在跑的记为已停止
internal/profile           profile 目录生成、bundle add/remove（npm/.tgz）、--dump-config 校验、按归属组装（首期只有个人）
internal/plugins/host      插件生命周期：签名校验、读 package.json 的 engines.dsh 与 alcove 字段、经 dsh plugin add/remove 安装卸载、边车子进程启动、JSON-RPC、崩溃限频
internal/plugins/caps      能力授权：settings_page, web_page, workspace_hook, runtime_launch_hook, provider_endpoint, background, inbox, deep_link, plugin_install, browser
internal/plugins/api       宿主对插件暴露的 RPC：workspace.list/get/attach/detach、runtime.launchHook 注册、ui.register、settings.read/write、keychain.ref（只给引用不给值）、log
internal/policy            策略快照读取（由插件写入 settings 的受保护段）：executors.local.enabled、update.source、plugins.allowed/required/require_signature
internal/update            更新（已实现；首期发布不配 updates，故不启用，见 PRD 0.3）：包一层 mygo.Updater（mygo build 产出的签名归档、差量包与 update-<平台>.json，ed25519 验签）；Mirror 是"更新源"：从企业镜像目录取清单，清单里的文件按文件名从同一目录取，验签不变。设置页"更新"：当前版本、检查更新（启动时与每 24 小时自动）、更新说明、下载并安装（进度）、立即重启、更新源（https，存 settings.json 的 updateSource）
internal/diag              诊断包导出与脱敏（已实现，设置页"导出诊断包…"）：zip 内含 about.json（版本、平台、运行中的运行时、边车状态）、settings/workspaces/credentials 记录、插件安装记录与插件设置、logs/ 全部（每个文件最多取末尾 4 MB；decisions.jsonl 只留时间、类型、运行时、工具名、结果与问题数，不含理由、问题与回答）、manifest.json；不含 dsh 目录（对话）。脱敏：凭据库里存的每个 key 与插件密钥按值替换（含 JSON 转义形式），再按形状替换（JSON 里 *key/token/secret/password/authorization/cookie* 字段、KEY=值、Bearer/Basic、sk-/ghp_/xox*/AKIA 形状），家目录换成 ~。读不到凭据库（如钥匙串锁着）就不导出。短于 4 字节的值不按值替换（会把正文改得面目全非），靠形状规则兜底。验收 A4：e2e/diag_test.go
installer/                 stage-runtime.sh 备随包运行时（darwin-arm64、darwin-amd64、windows-amd64），build.sh 打包，node.entitlements.plist；签名与更新密钥见 README.dev.md
e2e/                       端到端脚本与报告模板
```

## 3. 关键接口

### 3.1 运行时（dsh、Index 与插件运行时）

- 种类：内置 `dsh`（`node dsh.js --profile <ws-profile>`）与 `index`（`node <index>/bin.js --home <数据目录>/index`，见 Charter ADR 0005），另支持由持 `runtime_provider` 能力的插件通过 `runtime.register` 登记可选运行时（如 `@precinct/pi` → `pi`、`@precinct/codex` → `codex`，见 Charter ADR 0007）。新建工作区会话未配置默认运行时时使用 Index，旧任务记录的空 `Runtime` 仍表示 dsh；日常与定时任务使用各自的运行时设置。Index 与模型目录均读取 Alcove 自带的 `runtime/node_modules`（`ALCOVE_RUNTIME_MODULES` 可覆盖），不依赖 dsh 的安装目录。新建工作区任务在输入栏选择运行时并固定写入 `tasks.Task.Runtime`；设置 › 运行时可分别配置新建会话、日常任务（`origin="daily"`）与定时任务（`origin="schedule"`）的默认运行时。组织工作区使用设置里的默认运行时，插件编排的 `runtime.ensure` 默认使用 Index；所选插件运行时未就绪时明确报错，不静默降级。
- ADE 增量·执行者与组织工作区（ADR 0008 决定 6、8，设计第 4 节；M6 第四块已实现）：执行者再加 `claude-code`，沿用 `runtime_provider`，有托管与本机两种模式（见下）。云沙盒不走 `runtime_provider`，也不由 Alcove 拉起：它是第 3 层的执行者，由 Index 经 Cloister 编排器派发（ADR 0008 决定 2）。组织工作区可以用内置运行时和任何已登记的托管模式执行者，归 `cloister` 的组织工作区不拉起本机模式（3.4）。属主插件的会话没有任务记录时使用 Index，已有记录按记录的运行时启动，空值表示 dsh。已实现：组织工作区按所选执行者拉起（`openRuntime` 不再强制 dsh，作曲器与 mayRun 同样放开）；规则按宿主钩子求值：钩子失败或 `PRECINCT_ORG_BLOCKED` 拒绝一切执行者（含本机模式）；归 `cloister` 的组织工作区拒绝本机模式，报错只列本机实际可用的执行者；`PRECINCT_READ_ONLY=1` 时 dsh 照旧，声明 `readOnly` 的执行者注入 `ALCOVE_READ_ONLY=1`，没声明的拒绝；Index 与托管插件运行时必须走组织路由，宿主把 `PRECINCT_GATEWAY_URL`（补 `/v1`）、`PRECINCT_GATEWAY_TOKEN`、`PRECINCT_CREDENTIALS_FILE` 翻译成 `ALCOVE_CUSTOM_BASE_URL`/`ALCOVE_CUSTOM_API=openai-completions`/`ALCOVE_CUSTOM_MODEL`/`ALCOVE_CUSTOM_API_KEY`/`ALCOVE_CUSTOM_API_KEY_FILE`+`ALCOVE_CUSTOM_API_KEY_REF`/`ALCOVE_CUSTOM_HEADERS`，initialize 用 provider `custom`；归其他插件的工作区里，本机模式不吃钩子的路由与变量。
  - 非 dsh 执行者在组织工作区里拉起时：拉起钩子照旧返回 `provider{route,model}` 和组织变量，由宿主把路由翻译成执行者读取的 `ALCOVE_ROUTE_PATCH`、`ALCOVE_CUSTOM_*`，钩子本身仍不能设 `ALCOVE_*`（3.2 拉起钩子）。本机模式不吃钩子给的变量，见下。
  - 宿主对组织工作区的约束（ADR 0008 决定 8）：内置运行时和托管执行者走钩子给的组织网关路由；工作区只读期间以只读方式拉起；`PRECINCT_ORG_BLOCKED` 时拒绝启动；不碰个人凭据。只读由执行者的适配层实现（托管的 Codex 用 `read-only` 沙盒，Pi 与 Index 运行时在工具包装里拒绝写入）；做不到只读的执行者，只读期间不在组织工作区里拉起。
- ADE 增量·进程键与 worktree（ADR 0008 设计第 2、4 节；M6 第一块已实现按需 worktree 与合并/丢弃，排队与 `task.start` 携带在第二块）：运行时进程的键从 `(profile, cwd, Kind)` 加上 `Worktree` 一项（`internal/runtime/manager.go` 的 `Key`；`Cwd` 仍是工作区目录，`StopWorkspace` 照旧停掉整个工作区的全部进程）。勾选「独立 worktree」的任务一个 git worktree 一个进程，同一执行者因此可以并行跑多个任务，空闲计时、钉住、停止与运行中列表都按这个键；不勾选的会话照旧跑在工作区目录。
  - 位置 `<数据目录>/worktrees/<任务 id>`。分支：个人任务 `alcove/<任务 id>`，代码类 Issue 用 `issue-<id>` 前缀（重新分派时按 Cloister SPEC 3.7 另起新一代分支）。基线是任务创建时工作区的 `HEAD`。`task.start` 里的 `worktree` 只是一个名字，由宿主来建（第二块）。这一块的入口是新建任务作曲器里的「独立 worktree」开关（仅个人工作区；不是 git 仓库、本机没有 `git`、仓库还没有提交时置灰并给出原因）。
  - worktree 是按需的，不是默认：普通会话仍在工作区目录里跑。工作区不是 git 仓库、或本机没有 `git` 时建不了 worktree（创建报错）；非 git 目录里任务按顺序执行的排队规则在第二块随 `task.start` 一起做。
  - 被忽略的依赖按硬编码规则搬进 worktree（`internal/core/worktree`）：`git ls-files --others --ignored` 里名为 `node_modules`、`.venv`、`venv` 的目录在 worktree 同相对路径做符号链接（Windows 用 junction），父目录不存在或目标已存在就跳过；名为 `.env`、`.env.*` 且不超过 1 MiB 的文件按原权限拷贝。链接逐一记进 git 公共目录 `info/exclude` 的受管块 `# alcove worktree links (managed)`，使 worktree 里的 `git status`、`git add -A` 看不到它们。
  - 可写范围：运行时的可写范围除了 worktree，还要包括 git 公共目录里提交要写的部分。2026-12-02 在 macOS 上对 codex-cli 0.173.0 实测，最窄的干净集合是 `objects/`、`refs/heads/alcove`、`logs/refs/heads/alcove`、`worktrees/<git 实际名>`（读 worktree `.git` 文件的 gitdir 行，不猜）与 `packed-refs.lock`（不存在也授，否则提交虽成功但带一条非致命沙盒报错）；给整个 `.git` 反而过不了 `worktrees/<名>/index.lock`。2026-12-18 起执行者拿不到整个 `refs/heads/alcove` 目录（有了它执行者能自己建分支、也能改别的任务的分支），只拿任务分支自己的 `refs/heads/<分支>`、`logs/refs/heads/<分支>` 两个文件及其 `.lock`；文件授权建不了目录，而 `pack-refs` 会在 `refs/heads/alcove` 空了时删掉它，所以宿主每次拉起运行时先把这两个文件所在的目录建好。卡片沙盒（Linux 上用绑定挂载，不存在的锁文件挂不上）仍授目录。HEAD、索引和 HEAD 的 reflog 同在 `worktrees/<名>/`，按路径挡不住执行者切分支、分离 HEAD 而不同时挡掉它自己的 rebase，这一层由宿主提交与推送前处理（`worktree.TakeBack`）：HEAD 切到本 worktree 新建的、接着任务分支往下的分支时，任务分支快进过去、HEAD 切回、那条分支删掉；HEAD 分离、分支不接着任务分支、或分支不是本 worktree 建的，拒绝（`worktree.commit` 回 `-32032`，`worktree.publish` 回 `reason: "off_branch"`），哪条分支都不动；都记 `decisions.jsonl`（`kind: "code.branch"`）。宿主对非 dsh、非 Index 的运行时注入 `ALCOVE_WORKTREE_GIT_WRITABLE`（os 路径列表分隔、EvalSymlinks 后的绝对路径），`precinct-runtimes` 的 codex 适配层把它拼进 `sandbox_workspace_write.writable_roots`。dsh 与 Index 的边界就是会话 cwd、不能按路径放宽（同次实测），不注入；执行者本就不该自己提交，合并时由宿主提交。
  - 合并与归档：任务视图有「合并到工作区」（运行时忙时置灰）：工作区有未提交的跟踪改动先拒绝；worktree 脏时先在 worktree 里 `add -A` 并提交（`Alcove 任务：<标题>`，仅当 `user.email` 为空时用 `-c` 传 Alcove 身份，绝不写 git config），再 `--no-ff` 合并进工作区当前分支（`合并 Alcove 任务：<标题>`）；冲突时保留合并现场，打开「Git 冲突与 AI 动作」列出冲突文件，可逐处选择、手改后暂存或交给 Agent 处理。合并、变基和拣选都可继续，确认中止后才执行对应的 `--abort`。删除任务先停它的运行时：worktree 干净且没有未合并提交才随删（先 `os.Remove` 删掉依赖链接——绝不 RemoveAll，防止顺链接进真 `node_modules`——再 `git worktree remove` 与 `branch -d`）；否则拒绝并给「丢弃改动并删除」。移除工作区时删掉干净已合并的，其余留在盘上并记下路径。
  - 生命周期事件照旧按进程发 opened/closed（一个 worktree 进程一份），事件的 workspace 视图加可选 `worktree`（绝对路径）；拉起钩子 ctx 同样加 `worktree`。几处按 `Key{Profile, Cwd}` 找运行时的代码（预览窗格、`RefreshBridge`、sessions）保持指工作区共享进程，有意不变。
  - 要跟着改的地方（这块已改）：`Manager.Ensure`、`Pin`、`Info`、`List`（按 cwd 后排 worktree）、`Key.String()`；`app.OpenTaskRuntime`（有 worktree 的任务走它，其余照旧 `OpenWorkspaceRuntime`）；`tasks.Task` 加 `Worktree`；worktree 目录被用户删掉时给出明确错误并 `git worktree prune`。
- ADE 增量·两种模式（ADR 0008 决定 7 与设计第 3 节；M6 第四块已实现）：`runtime.register` 增加可选字段 `mode: managed | native`，供界面显示和策略判断，缺省 `managed`；`ProviderSpec` 与 `ProviderInfo` 各加一个 `Mode`。
  - `managed`：ADR 0007 的现有行为。配置、缓存与会话隔离在 `<数据目录>/runtimes/<kind>`，用 Alcove 凭据，注入 SOUL。回连失败一律拒绝放行（ADR 0007 决定 6）。
  - `native` 的登记：由插件边车在 PATH 上找到 `codex`、`claude`，解析成绝对路径后再 `runtime.register`（所以 `RegisterProvider` 对绝对路径的要求不用改）；`kind` 与托管模式分开，例如 `codex` 与 `codex-native`，两者可以同时登记，进程键里的 `Kind` 也就区分了模式。找不到命令时不登记。
  - `native` 的拉起：只给工作目录和任务说明；不注入 SOUL（不设 `ALCOVE_SOUL_FILE`）、「关于我」与全局技能（不设 `ALCOVE_PERSONAL_HOME`）、Alcove 凭据，也不注入拉起钩子给的变量（`ORIEL_HOST`、`PRECINCT_*_CLI` 等）；沿用用户自己的家目录、登录或订阅、MCP 和 skills。Index 要交代的上下文写进任务说明。执行者以它自己的身份工作，Index 的身份只在第 2 层。所以 ADR 0007 决定 4、5、8 只对托管模式成立。Alcove 负责派发、监管（进程组、空闲退出、钉住、停止）、审批映射和 diff。
  - `native` 的审批：Alcove 给能给的最严参数。Codex 用 `workspace-write` 沙盒加 `on-request` 审批；Claude Code 以 stream-json 模式运行，用 `--permission-prompt-tool` 把权限请求交给 Alcove 宿主提供的 MCP 工具，再映射到 `alcove-bridge/1`；这个工具连不上时一律拒绝。用户自己的配置可能放得更宽，Alcove 只能保证收到的请求都进审批收件箱。
  - `claude-code`：托管模式用同一套驱动，配置放在 `<数据目录>/runtimes/claude-code`，凭据只用 Alcove 的 Anthropic 凭据或经路由转换，做法同 ADR 0007 对 Codex 的处理。
  - 两种模式都过 `executors.local.enabled`（PRD F7）；组织工作区里不设白名单（3.4）。
  - 已实现：`openOnce`/`launchWith` 对本机模式跳过 SOUL、个人上下文、凭据、调参与路由注入，只留桥接端点、`ALCOVE_NODE`/`ALCOVE_RUNTIME_MODULES`、worktree 可写根与 `ALCOVE_READ_ONLY`；界面在运行时选择、面板、收件箱与运行时面板上以「· 本机」「· 托管」区分。`runtime.register` 加 `mode` 与 `readOnly`。
- 非本机运行时（含组织工作区）的启动环境按用户的「网络代理」设置注入 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY` 及小写变量：默认跟随 macOS/Windows 系统静态代理，无配置时回退宿主环境，PAC-only 不代理并提示一次；手动仅接受 HTTP 代理，不用代理清除继承的上述变量和 `ALL_PROXY`，本机模式保持原环境。
- 启动：cwd = 工作区目录（ADE 增量下为任务的 worktree），env 注入 `DEEPSEEK_API_KEY`/`DEEPSEEK_BASE_URL`（或 provider 对应变量）、`ALCOVE_SOUL_FILE`（解析后的 `SOUL.md`）、`ALCOVE_NODE` 与 `ALCOVE_RUNTIME_MODULES`（供 `index` 与插件运行时适配层复用随包 Node 与 `pi-ai`），并由 `runtime_launch_hook` 允许插件追加 env（如 `ORIEL_HOST`、`PRECINCT_*_CLI`）。 非 `native` 运行时（含插件 `runtime.ensure`、`daily`）还按启动 profile 的安装记录，将 `alcove.skillDirs` 的现存绝对目录按插件名、声明顺序排列，以系统路径列表分隔符拼成 `ALCOVE_PLUGIN_SKILL_DIRS`；没有目录或 `native` 时不设置，缺失目录按插件名记入 `plugins.log` 后跳过。dsh 桥接将这些目录追加到 `customSkillDirs` 的个人技能目录之后，个人同名技能优先。同样按启动 profile 启用的插件，非 `native` 运行时还拿到 `ALCOVE_MCP_CONFIG`：宿主把各插件的 `alcove.mcp` 写成 `<运行目录>/mcp/<内容摘要>.json`（0600，`{ mcpServers: { "<包名末段>-<服务器名>": { plugin, command, args, cwd, env } } }`，命令解析成绝对路径、`node` 换成 Alcove 的 Node，`${package}` 换成包目录，cwd 为工作区目录；env 另加 `ALCOVE_WORKSPACE_ID`、`ALCOVE_WORKSPACE_DIR`、`ALCOVE_NODE`、只读时的 `ALCOVE_READ_ONLY=1`，以及宿主通道 `ALCOVE_PLUGIN_HOST`/`_TOKEN`）。插件集合没变时文件不变、空闲运行时不重启；变了下次打开时重启空闲运行时。启动时清掉旧文件。运行时怎么用这份配置见 Charter protocols.md「插件 MCP 与宿主调用」。实现：`internal/app/pluginhost.go`；e2e：`e2e/plugin_mcp_test.go`。
- 就绪：JSON-RPC `initialize` 成功；超时 60 s 判失败并展示 stderr 尾部（全新安装后首次拉起，Windows 杀毒会扫描随包运行时，实测超过 15 s；之后约 3 s）。
- 审批与提问：`dsh-sdk-app`（rc.5）没有审批通道，审批请求直接判 `unavailable`（验证报告第 4 节）。Alcove 随包带第一方 bundle `@precinct/alcove-bridge`（`bridge/`），装进每个工作区 profile。它的 patch 关掉 `session-log-deepseek`，补上 sdk 模板缺的 `ask_user_question` 工具（`@deepseek-ai/dsh-tool-ask-user`），并挂 `approval/request` 与 `user-questions/request` 两个终端监听器，经本机 IPC 回连 Alcove。连接约定同 Charter protocols.md 的宿主回连约定：`ALCOVE_BRIDGE_HOST` / `ALCOVE_BRIDGE_HOST_TOKEN`，令牌每次拉起一个、一次性，握手后从进程环境删除。协议 `alcove-bridge/1`，每行一个 JSON-RPC 帧：
  - bridge → 宿主 `host.hello { protocol, token, pid }`
  - bridge → 宿主 `approval.ask { requestId, sessionId, toolName, callId?, reason, displayReason? }` → `{ outcome: "allowed-once" | "rejected" | "cancelled" }`。`displayReason` 是 dsh 多语言文本（字符串或 `{ en, zh }`），界面按语言取，`reason` 是给模型看的原文。
  - bridge → 宿主 `questions.ask { requestId, sessionId, callId?, questions[] }` → `{ answers: [{ id, selected[], custom? }] }`
  - bridge → 宿主通知 `request.cancel { requestId }`：dsh 撤回了请求（回合取消等），界面关掉对应卡片。连接断开时宿主同样关掉该运行时的所有卡片。
  - 宿主 → bridge 请求 `session.cancel { sessionId }` → `{ cancelled }`：取消该会话正在跑的回合并丢掉排队的消息（插件会话的 `session.cancel`）；会话不在本进程回 `cancelled: false`。
  - bridge → 宿主 `pane.open { url }`、`file.open { path }`、`preview.register { extensions, url }`，都回 `{ ok, reason? }`：同一个 dsh 进程里别的插件经 bridge 提供的服务 `alcoveHost`（三个方法 `openPane`、`openFile`、`registerPreview`，只返回成不成和原因，不抛错）请宿主做的三件事。握手成功之后才提供这个服务，没连上 Alcove 时插件拿不到它；插件用 `ctx.inject(['alcoveHost'], …)` 取，谁先加载都行。`pane.open` 把本工作区的窗格开到插件自己在 dsh 进程里起的页面，地址只收 `http://127.0.0.1:<端口>/…`，用户接手着窗格时拒绝；`file.open` 用系统默认程序打开工作区里的一个文件（按真实位置判断，指到工作区外的链接不算）；`preview.register` 登记这几种扩展名的预览页地址，地址里的 `{path}` 代表文件在工作区里的相对路径（可选的 `{workspace}` 代表工作区 id），扩展名必须有已装插件在 `alcove.previews` 里声明过。登记按运行时记，bridge 断开即作废，运行时重新起来之后插件要重新登记。这三条都不弹审批。实现：`internal/runtime/bridge.go`（`PluginHost`）、`internal/app/preview.go`；e2e：`e2e/preview_test.go`。
  - 宿主不可达或握手失败时监听器交给下一个（即 dsh 默认的 `unavailable`），不放行。
  - 每个审批结果与回答追加一行到 `<数据目录>/logs/decisions.jsonl`（PRD F3）。组织工作区里的那一行另带 `workspaceId`，插件持 `session_export` 时再带会话仓库的 `sessionId`（ADR 0013）。
- 模型端点：dsh 自带 DeepSeek 适配器讲 Anthropic Messages API。指向 OpenAI 兼容端点（含本机 Gatehouse，`http://127.0.0.1:7788/v1`）时，在 profile patch 里配 `@deepseek-ai/dsh-llm-pi-ai` 的 `openai-completions` 路由，静态请求头 `X-Gatehouse-Source: alcove`。
- 个人上下文：所有个人工作区共用一份「关于我」和一组全局技能，放在 `<数据目录>/personal/`（`AGENTS.md`，最多 16 KiB；`skills/<name>/SKILL.md`，最多 200 个）。只有拉起个人工作区的运行时才注入 `ALCOVE_PERSONAL_HOME`；组织工作区（归插件的）没有；插件用 `runtime.ensure` 拉起的运行时只在传 `personal: true`（需要 `personal_context`）且没被别的插件认领时才有，例如个人的 Index 助手（Charter ADR 0010）。bridge 据此做两件事：patch 给 `skill-filesystem` 加一个 `customSkillDirs`（技能随改随生效）；bridge 插件按 mtime 与大小缓存读取 `AGENTS.md`，经 `systemPrompt.context`（`alcove:personal-profile`，order 130）放进每一步的运行时上下文，位于缓存的历史之后，改了下一回合就生效，也不破坏提示缓存。不走 dsh 的 `agent-instructions`：它只读进程 home 下的用户级 `AGENTS.md`，配置里的 `dshHome` 按设计被忽略。内容由持 `personal_context` 的插件写（见 3.2）。实现：`internal/core/personal`、`internal/app/personal.go`、`bridge/lib/index.js`；e2e：`e2e/personalctx_test.go`。
- 空闲：最后一个会话事件后计时，默认 600 s；钉住则不退。窗格正显示这个运行时里的插件供的页面（预览）时也不退，换模型时也先不重启它：窗格每次显示、隐藏或换页都告诉 `app.PaneShows`，页面的主机和端口是这个运行时登记过或开过的就拉住，和用户的钉住是两个标志，互不影响，不跨重启。`app.Config.RuntimeIdle` 可以改这个时长，目前只有整链验收用它（缩到 10 s），界面和策略里还没有入口。
- 退出：先 `shutdown` RPC，5 s 后强杀；记录会话 JSONL 是否完整（文件尾校验）。

### 3.2 插件包与宿主扩展协议 v1

插件包由 Alcove 自己安装（Charter ADR 0009，取代 ADR 0001）：npm `.tgz`，必须在 `package.json` 声明 `alcove`；没有 dsh、pnpm 也能安装和使用宿主能力。

**包格式**

```
<name>-<version>.tgz          npm pack 布局，条目都在 package/ 下
<name>-<version>.tgz.sig      Ed25519 分离签名：一行标准 base64，内容为对 .tgz 的 32 字节 SHA-256 摘要的 64 字节签名
package.json
  name, version, description
  engines.dsh                 可选；声明时校验范围，带 bundle 且有 dsh 时比对版本
  dsh.bundle.patch            可选；只有 dsh bundle 声明，指向包内组合包 patch 文件
  dependencies                必须为空，除非每项都列入 bundleDependencies 且随包包含 node_modules/<依赖>/package.json
  alcove:
    protocol: 1
    host: "<Alcove SemVer 范围>"
    requires: ["<插件名>@<范围>"]          宿主侧依赖，安装前检查
    capabilities: [...]                   见 internal/plugins/caps
    profiles: ["personal" | "daily" | "worker" | ...]   启用的工作区种类；personal 指个人工作区，其余为 daily 或组织名
    sidecar: { windows: "bin/<name>.exe", darwin: "bin/<name>" }  可选；键是 GOOS，macOS 边车须为 arm64+amd64 通用二进制并签名
             或 { node: "lib/sidecar.mjs" }  用 Alcove 的 Node 跑包内脚本，不能和按 GOOS 的写法混用
    mcp: { "<服务器名>": { command, args?, env? } }  可选；插件的 MCP 服务器（stdio），交给运行时。服务器名 ^[a-z0-9][a-z0-9-]{0,31}$；command 为 "node"、包内相对路径或按 GOOS 的对象；args 与 env 的值里 ${package} 换成包目录；env 不得设 ALCOVE_* 、PATH、NODE_OPTIONS、DSH_HOME
    ui: [...]                             声明式 UI schema v1
    skillDirs: ["skills"]                 可选；包内相对目录，每个目录含 <name>/SKILL.md 及其引用文件
    previews: [".docx"]                   可选；它在窗格里预览哪几种文件（小写扩展名，带点），装包时记进安装记录
    assistant: true                       可选；Index 的助手那一面（Charter ADR 0010），要同时有 inbox 能力；装了几个时取最早装的那个。侧栏第一项用 SOUL 的名字和 Index 头像，不进插件那一组
```

- 技能目录：`alcove.skillDirs` 不得为空项、绝对路径、含 `..` 路径段或重复目录；声明随安装记录保存；按工作区归属（personal / daily / 组织）选出启用的插件，从 store 解析路径，工作区所属插件也启用。迁移失败的旧记录继续使用旧包目录。

- 预览：在「文件」、任务改动的文件、工具调用的路径这三处点文件都走 `shell.openPath(工作区, 路径)`。这个工作区启用的插件声明了它的扩展名时，走 `app.OpenPreview`：运行时没起来就先拉起，等插件登记了地址（`preview.register`）再把窗格开到那一页，这段时间窗格显示「正在启动预览」；运行时就绪后 20 秒（`app.DefaultPreviewWait`）内没登记，或者运行时中途退出，就改用系统默认程序打开并在顶上说明原因。没有插件声明的类型、工作区外的文件照旧用默认程序打开。预览页不是 Agent 在操作浏览器，窗格上不出现「Agent 正在操作」和「接手」。插件的边车登记过这个扩展名（`preview.register`，见宿主调用）时直接开边车的页面，不拉起运行时；边车刚启动还没登记时同样等上述时长。

- 所有包禁止 preinstall、install、postinstall、prepare 脚本；Alcove 不运行安装脚本，也不调用 pnpm 解依赖。
- 签名：Ed25519，公钥随 Alcove 内置（`cmd/alcove/trusted-keys.txt`，构建时嵌入；一方密钥 key id `bb9bc560f011a603`，私钥只在发版用的 Mac 上），可由策略追加组织公钥。开发构建（版本以 `-dev` 结尾）另读 `ALCOVE_DEV_TRUSTED_KEYS`（逗号分隔）和 `ALCOVE_DEV_ALLOW_UNSIGNED=1`，正式构建忽略这两个变量。dsh/pnpm 不验发布者签名，签名只由 Alcove 校验。

**安装流程（F5）**

1. 选择 `.tgz`（同目录需有 `.sig`）→ 先复制一份快照到 `plugins\staging\`，对快照算摘要、按摘要校验签名，之后的检查与安装都只用这份快照，源文件再改也不影响。
2. 检查 `alcove`、协议、`alcove.host`、能力、依赖和包内路径；`engines.dsh`、`dsh.bundle` 可省略，声明后仍校验。未随包提供的运行时依赖以 `dependencies` 问题码拒绝。签名算法、信任公钥与开发例外不变。
3. 展示能力清单，用户确认；锁内重查安装状态、`alcove.requires` 与需要操作的 dsh profile 冲突。同名同版本拒绝（待卸载记录允许重装），不同版本视为更新；不接管用户手工装入 dsh 的同名包。
4. 保留已校验归档于 `plugins/packages/`，用 Go tar/gzip 解到临时目录，再重命名到 `<数据目录>/plugins/<name>/<version>/`（作用域名保留 `@scope/name`）。名称的每一段及版本目录名拒绝末尾句点、空格和 Windows 设备名（大小写不敏感，含扩展名）；包名不得与 `plugins/` 下宿主自用的条目同名（`packages`、`staging`、`installed.json`、`preinstalled.json`、`task-grants.json`、`inbox`、`settings`，大小写不敏感）；删除前验证目录严格位于对应插件目录内，拒绝符号链接父目录。拒绝绝对路径、`..`、符号链接、硬链接、设备、FIFO 和越界条目，保留普通文件执行位。
5. 只有声明 `dsh.bundle` 且 dsh 可用时，额外沿用 `dsh plugin --profile <p> add`、bundle 选择与 `--dump-config` 校验，包含兼容包仓 `alcove-plugins`。失败按原流程撤销、恢复旧版；回滚失败保留归档与 `incomplete` 记录。没有 dsh 时记录 `dshPendingProfiles`，旧 `dshPending` 布尔记录在读取时迁移；下次 dsh 启动创建 profile 后逐个补装和校验，已完成的 profile 重开不重复修改，待处理列表清空后清除插件级 pending；无 bundle 的包不调用 dsh（移除先前版本的 bundle 除外）。离线更新保留旧 profile 引用的归档，失败不会删除复用归档。
6. 全部成功后原子替换插件目录的 `current`（完整安装记录），保留旧版本目录。应用在启动恢复/迁移后、安装/更新/卸载后及运行时退出时触发回收：仅删除非当前且无运行中进程的 `Spec.Env`、命令或参数引用的版本；启动中的运行时也阻止回收。`plugins/installed.json` 保存索引，读取以 `current` 为提交点恢复，半途退出仍用旧版；更新失败不改旧 store。边车、头像、技能从 `storeDir` 读取，预览声明与 `targets` 一起保存在记录中；`targets` 是启用的工作区种类，`profiles` 只记录实际装过的 dsh profile，`dshStore` 单独记录兼容包仓归属，延迟安装不接管手工同名包。
7. 卸载先停边车和插件自身运行时，标记 `incomplete`。dsh 不可用且仍拥有 profile 安装时另记 `removing` 并保留记录及归档，插件从安装列表隐藏、停止启用技能/边车/预览；首次 dsh 启动清理所有记录的 profile 后删除记录。同名重装可接管该记录，不误判为手工包冲突。store 目录按运行时引用延迟回收；失败保留可重试记录。
8. 启动时将没有 `storeDir` 的旧记录按保留归档重解包一次，核对已记录的摘要，并执行与新安装相同的自包含依赖检查（`bundleDependencies` 声明且归档中存在）。依赖不满足时不设置 `storeDir`，保留旧 dsh 路径，在 `plugins.log` 记录插件名和原因，并保存 `legacyCheckedVersion` 避免每次启动重试该版本；归档丢失或校验失败则记日志并继续使用旧 dsh 路径，不破坏旧安装。
9. 预装 `cfg.Preinstall`（`runtime/plugins/*.tgz` 与 `.sig`）走同一安装/更新入口，按 `alcove.requires` 排序；`plugins/preinstalled.json` 仍保证用户卸载后不再装回。

实现：`internal/plugins/host`、`internal/plugins/pkg`、`internal/app`；e2e：`e2e/standalone_plugins_test.go`、`e2e/plugininstall_test.go`；市场、更新与预装：`internal/app/market.go`。

**宿主扩展协议 v1（边车，JSON-RPC 2.0 over stdio）**

```
握手   host → plugin: hello{ protocol: 1, alcoveVersion, dshVersion, grantedCaps[] }
       plugin → host: ready{ name, version, uiContributions[] }
宿主提供（plugin 可调）
  workspace.list() / workspace.get(id)     结果含 owner："personal" 或 attach 了它的插件名
  workspace.attach({workspaceId})          需要 provider_endpoint；工作区归本插件，本插件包装进该工作区 profile（卸载插件时一并移除）；已打开的运行时被停掉，下次打开按新归属拉起；已归别的插件 → -32030
  workspace.detach({workspaceId})          需要 provider_endpoint；工作区回到 personal，插件包移出 profile（插件本身声明了 personal 的除外），停掉已打开的运行时；未知或已移除的工作区直接成功
  layers.state({workspaceId}) → { layers, reason, waiting }  需要 provider_endpoint，限本插件 attach 的工作区；layers 表示这个工作区的会话跑在会话层里（Charter ADR 0015：macOS、非 git 文件夹、有 LayerFS、没超上限），否则 reason 说明为什么；waiting 是等写入权的合回数
  layers.flush({workspaceId}) → { merged }  同上；按一轮结束的先后合回等写入权的会话层（插件拿回租约并拉取之后调），合回前仍先问钩子，又只读了就停下
  layers.snapshot({workspaceId, sessionId}) → { commit, branch, dir }  同上；提交这个会话的会话层，把会话分支的最新提交整份导出到 dir（只含这个提交的文件，留到这个会话下一次 snapshot 或会话删除），文件类 Issue 交付用（ADR 0015 决定 7）。钩子给 PRECINCT_LAYER_DELIVER=1 的工作区，会话层开层时记为「交付」：每轮结束只提交、不合回文件夹，也不带入文件夹的变化
  layers.purge({workspaceId}) → {}  同上；停掉这个工作区的所有会话，强制卸掉会话层，删掉 <数据目录>/layerfs-org/<id> 和 layers-org/<id>，没合回的改动一并丢弃，个人的会话层不受影响。插件删组织工作区文件夹前调；插件没调完就退出时，workspace.detach 补清
  session.prompt({workspaceId, sessionId, text}) → { messageId }  需要 workspace_session；在本插件 attach 的工作区里给插件自己的会话（id 形如 task-<id>，不能是工作区自己的 main-… 对话）排一条消息，按正常路径拉起该工作区运行时（launch hook、owner 路由）；审批与提问照常弹在该工作区。会话空闲后宿主发 onSessionIdle。不归本插件的工作区或别的 id → -32030
  session.cancel({workspaceId, sessionId}) → { cancelled }  需要 workspace_session；经 alcove-bridge 取消该会话正在跑的回合并丢掉排队的消息；会话不在运行回 cancelled:false
  sessions.configure({workspaceId, upload: required|off, notice?, pending?}) → {}  需要 session_export（Charter ADR 0013 S1）；只对本插件 attach 的组织工作区，个人工作区与别人的 → -32030。设定这个工作区的会话是否导出、输入框上方的提示行与待上传条数
  sessions.list({workspaceId, since?}) → { sessions: [{sessionId, taskId, seq, status, updatedAt}] }  需要 session_export；会话账本里这个工作区的会话
  sessions.read({workspaceId, sessionId, fromSeq, limit?, redaction: {key, kinds?, includeReasoning?}}) → { manifest, events, lastSeq, more, redaction: {version, hits} }  需要 session_export；按 seq 读账本（limit 缺省 500、至多 2000，一页至多约 1 MiB）。交出前在本机脱敏：凭据库与运行时环境里的已知密钥按值换成 «secret:名字»，其余文本按 Gatehouse 公开规则包（`precinct-gatehouse/redact`）换成 `{{KIND_hash8}}`（HMAC 用插件给的组织密钥），SECRET 一律打码，其他类别 kinds 里写 keep 才保留；reasoning 缺省只留占位，工具结果超过 64 KiB 截成首尾各 8 KiB
  onSessionChanged({workspaceId, sessionId, seq, reason: turn|compaction|end|approval})  宿主 → 持 session_export 的 owner 插件：组织工作区的会话在回合结束、压缩、审批、结束时长了。会话账本在 `<数据目录>/session-export/<工作区>/`：每个会话一个仓库自己的 UUID（与任务 id 分开）、seq 从 1 连续，事件 type 为 message、reasoning、tool、subagent、compaction、notice、approval、artifact（diff，合并前和 worktree 删除前）、layer（ADR 0015 合回）、revise；工作区 detach 或删除时一并删除。个人工作区不记账本
  session.prompt({runtimeId, sessionId, text, messageId?, mode?, agent?}) → { messageId, duplicate, running }  需要 background，限本插件 ensure 的 Index 进程。sessionId 匹配 ^[A-Za-z0-9._:-]{1,140}$。mode 可用 queue、steer、inject；agent 可设 systemPrompt、tools（字符串数组）、model（default 或 tool）。宿主填入 source={kind:"plugin",plugin:包名}。重复 messageId 不重复排队。running 表示 Index 应答时该会话还有执行中或排队回合。为 true 时宿主会跟踪到 onSessionIdle，包括重放和并入回合的 inject。空闲时 inject 只写入历史。workspaceId 与 runtimeId 二选一，工作区形式不接受这些选项；参数错误或对其他种类发 runtimeId prompt 回 -32602，未知、未获授或已替换的进程回 -32030。
  session.cancel({runtimeId, sessionId}) → { cancelled }  需要 background，取消本插件 ensure 的同一进程上的会话。
  task.start({id, title, prompt, detail?, origin?}) → { accepted, workspaceId?, sessionId?, reason? }  需要 workspace_task；请用户选一个自己的工作区来跑插件的任务。origin 可选 "daily" 或 "schedule"，按设置里对应的默认运行时固定写入授权与任务记录（未填时跟随新建会话默认运行时）。宿主在该插件的对话视图和「等你处理」里画确认卡（标题、detail 的 markdown、每个个人工作区一个"在「X」里运行"按钮（当前项目在前，最多 4 个）和"拒绝"），工作区由用户选，插件无权指定。同意后宿主记下授权（plugins/task-grants.json，插件 + 工作区 + 会话 + 运行时），在侧栏该工作区建任务（标题为 title，标签为插件显示名），把 prompt 作为会话 task-<id> 的第一条消息发出；此后该插件可以对这个会话用 session.prompt/cancel，并照常收到 onSessionIdle。调用一直等到用户回答；用户拒绝或调用被插件取消回 accepted:false；同一 id 再问（插件重启后）直接回原来的答复，不再打扰用户。ADE 增量（ADR 0008，已实现）：`daily-tools` 的 `task.launch` 增加可选字段 `executor`、`worktree`（ADR 0007 里 `task.launch` 与宿主的 `task.start` 一一对应，这里同样落到 `task.start`）；带 `executor` 时宿主只核对两件事：执行者是否已登记，能否满足当前工作区的只读要求；做不到回 `accepted: false` 并带 `reason`，Index 换一个或请人决定。`worktree` 是名字，由宿主来建；同一个 Ticket 第一次拉起时由用户确认工作区，之后它的子 Ticket 沿用，不再逐个确认
  runtime.register({kind, title, command, args?, env?, mode?}) / runtime.unregister({kind}) → {}  需要 runtime_provider；向宿主登记或撤销一个可选个人工作区运行时（dsh 与 index 为保留名），进程仍由宿主 runtime.Manager 按 (Profile, Cwd, Kind) 拉起与监管；边车断开或插件卸载时自动撤销并停掉对应进程。ADE 增量（ADR 0008，已实现）：mode 为 managed | native，缺省 managed；本机模式由边车在 PATH 上解析出绝对路径后再登记，kind 与托管模式分开（如 codex 与 codex-native）；进程键改为 (profile, worktree, Kind)；见 3.1
  tasks.upsert({ id, parentId?, title, state, origin, workspaceId?, worktree?, executor?, order?, editable?, deliverable?, actions?, detail? })  需要 task_source（ADE 增量，ADR 0008；M6 第二块已实现）；把任务推进任务面板，同 id 再调即更新。语义见下面的 task_source 一条
  tasks.remove({ id })                    需要 task_source（同上）；把任务从面板撤下
  runtime.providers() → { localEnabled, providers: [{ kind, title, mode?, readOnly?, ready, builtin }] }  需要 workspace_task；宿主这一刻能为任务拉起的执行者清单（内置与已登记的插件运行时，含就绪状态）与 executors.local.enabled 总开关。清单变化（插件登记或撤销运行时）时宿主给持 workspace_task 的边车推 onProvidersChanged 通知，参数是同形状的全量结果；首个用例：daily 边车据此组 host.hello 的 executors（ADR 0008）
  runtime.registerLaunchHook()            需要 runtime_launch_hook；之后宿主在每次拉起前调 plugin.launchHook(ctx) 取 env/profilePatch
  runtime.ensure({profile, cwd, env?, kind?, routeGeneration?, personal?}) → { runtimeId, kind, home? }  需要 background；personal:true 另需 personal_context，没被认领时注入 `ALCOVE_PERSONAL_HOME`（「关于我」与全局技能），被认领时忽略。省略 kind 使用 index；显式 dsh 使用 dsh profile，其他值回 -32602。Index 通过 Node 启动，home 为 <cwd>/.alcove-index；未配置 Index 回 -32021。只允许插件自己装入的非工作区 profile（如 daily），cwd 须为已存在的绝对目录；env 是插件给的变量（如 DAILY_TOOLS_HOST/_TOKEN），保留名（ALCOVE_*、DSH_HOME）被拒（-32602）；凭据由宿主注入，拉起前同样问拉起钩子（ctx 带 `plugin`，见下文"认领"）。插件可用 routeGeneration（字符串）标记当前模型路由。同一认领者下代次变更时，忙碌或被页面占用的旧进程令 ensure 失败，可稍后重试。空闲后重新拉起进程并返回新句柄。认领归属变更仍立即停用旧进程。卸载插件时一并停掉这些运行时。
  ui.register(contribution)               需要 settings_page 等能力；contribution 为声明式 schema
  ui.update(id, data)                      刷新卡片/侧栏数据
  settings.read(ns) / settings.write(ns, v) 命名空间隔离，策略段只有带 policy_write 能力的插件可写
  keychain.ref(name) / keychain.resolveForRuntime(ref)  值只在拉起 dsh 时由宿主注入，插件拿不到明文
  plugins.list() → { plugins[]{ name, version, incomplete } }   需要 plugin_install；已装插件
  plugins.trustedKeys() → { keys[] }       需要 plugin_install；宿主信任的 Ed25519 公钥（base64），供市场先自查签名
  plugins.install({path}) → { installed, name?, version? }  需要 plugin_install；path 为本机绝对路径的 .tgz（同目录有 .sig）。宿主按安装流程 1–2 验签、预检，有问题直接报错（不问用户）；否则在插件页顶部弹确认（新装或"更新 a → b"，注明由哪个插件发起），用户拒绝回 installed:false。每次都由用户确认，市场插件无法静默安装
  browser.navigate({workspaceId, url}) / browser.back / browser.forward / browser.reload({workspaceId}) → BrowserState  需要 browser；驱动 Alcove 浏览器里该工作区的页面（每个工作区一页，按需创建），等加载完或 30 秒后返回；同时在该工作区打开浏览器窗格并标出"Agent 正在操作"。只开 http(s) 与 about:blank
  browser.eval({workspaceId, code}) → { value }  需要 browser；code 作为 async 函数体在页面里执行（return 取值），不受页面 CSP 限制
  browser.capture({workspaceId}) → { png }  需要 browser；页面当前画面，base64 PNG
  browser.state / browser.close({workspaceId}) → BrowserState  需要 browser；state 不创建页面（没有时 open:false），close 销毁页面并收起窗格
  BrowserState = { open, url, title, loading, canGoBack, canGoForward, error? }。浏览器是工作区页右侧的窗格（地球按钮开关，占右栏的位置），用户可在里面自己浏览、随时接手；页面用独立的持久数据存储（mygo.NewSession("browser")），不与用户的浏览器或 Alcove 自身共享 Cookie；新窗口在同一页打开。系统 WebView 转交的相机、麦克风、定位和通知请求显示来源并询问用户，默认拒绝。菜单可另开工作区独立配置档或自定义配置档；插件的 `browser.*` 只操作原页，Agent 的浏览器工具可操作共享配置档的全部标签页，独立配置档的页面两者都碰不到。历史、收藏和搜索引擎按配置档保存，控制台和网络记录仅在页面内保留（面板的记录一直开着、只记摘要；Agent 的 `browser_capture_start` 另开一份带方法和状态码的，用完即停）。设计模式把元素信息、批注和截图加入本机当前对话草稿，需用户自行发送。Agent 操作过的两分钟内，窗格工具栏有“接手”：用户接手后该工作区（含主区标签和独立窗口里的页面）除 state 外的 `browser.*` 一律报错（"the user has taken over the browser…"），直到用户点“交还给 Agent”。加载中工具栏显示停止按钮和细进度条；对话里浏览器工具显示为“打开网页 / 阅读页面 / 点击 / 输入…”，点击和输入显示点到的元素。实现：`internal/shell/browser.go`
  Agent 的浏览器工具（`alcove-browser`，本机 stdio MCP）：宿主能开页面时，非只读的托管运行时经 `.mcp.json` 同款配置拿到它，Alcove 里开的 Claude Code 与 Codex 终端经本次启动的 `--mcp-config` / `-c mcp_servers.alcove-browser.*` 拿到它（只读与计划模式不给，不写用户的 CLI 配置，令牌只在 `run/mcp` 的 0600 文件里）。工具都以 `browser_` 开头，词汇表在 `internal/core/browserctl/commands.go`：带 `@e` 引用的快照（全量或增量）、元素与坐标操作、拖放、上传下载、等待、截图（视口、整页、带标记）、PDF、取值、Cookie 与存储、控制台与网络记录、标签页。工作区与目录由宿主令牌决定，参数里不能指定。`browserctl.Controller` 由 `internal/shell/browser_control.go` 实现：同一工作区的调用排队；用户「接手」后正在执行的取消、排队的和新来的都报错，整个工作区的标签页都算（移到别的窗口、关掉其中一个也不解除），直到「交还给 Agent」。页面已在主区标签或独立窗口里时就地操作，不在右栏重复打开。读写 Cookie、清空存储、上传、下载、执行脚本、关标签页每次都弹确认；上传只收工作目录内的文件，下载只写工作目录内的新文件。输入是页面里派发的事件（`isTrusted` 为假），跨域 iframe 里的内容读不到、点不到
  personal.history({after?, limit?}) → { conversations[]{ workspaceId, workspace, taskId, title, updatedAt, cursor, messages[]{ role, text }, cut? }, next?, more }  需要 personal_history；用户在个人工作区里自己发起的对话（不含组织工作区，不含插件跑的任务），按对话视图保存的时间从旧到新（不按任务自己的时间：任务的时间先变、视图后存，按它翻页会跳过还没存的那一版），同一时刻保存的再按工作区与任务 id 排；after 是上一页的 next，或某段对话的 cursor（只收了一页的前几段时从那里接着读），格式 `<RFC 3339 时间>|<工作区>|<任务>`，只给时间的旧游标也收。只有用户与助手的正文，不含工具输出和推理；每条最多 4000 字，每段对话只留最后约 24 KB（cut:true），一页最多 50 段（默认 20）、约 96 KB
  personal.get() → { profile, skills[]{ name, description, source? }, soul{ name, text, custom, raw, baseline }, orgSoul{ name, text, baseline } }  需要 personal_context；soul 是设置 › SOUL（text 为渲染后的人设，raw 为原文，baseline 为 Alcove 附在人设后的底线），orgSoul 是组织工作区用的默认 SOUL 加上名字和组织底线
  personal.getSkill({name}) → { name, description, body, source? }  需要 personal_context
  personal.setProfile({text})               需要 personal_context；整份替换「关于我」，空串即删除
  personal.putSkill({skill{ name, description, body }}) / personal.removeSkill({name})  需要 personal_context；name 为小写字母、数字与连字符（≤64），dsh 不收的名字回 -32602；写入时记下来源插件
  inbox.post(item)                         需要 inbox；向通用对话视图投递。item = { id, kind:"message", text, ts, replyTo? } 或 { id, kind:"card", card:{ title, body, actions:[{ id, label, style?:"primary"|"danger" }] } }；id 必填（缺失 -32602），同 id 再投视为更新；text/body 为 markdown 子集（段落、粗斜体、行内代码、代码块、链接、列表）；卡片按钮走 onUiAction(contributionId=item.id, action=按钮 id, payload={})。可选 issue:{ id, title?, step?:"received"|"accepted" }（bots.post 的 item 同样可带，tasks.upsert 的任务可带 { id, title? }）：这条说的是组织的哪个 Issue、哪一步（收到、已接单）。同一个 Issue 走到同一步只弹一次系统通知，由最贴近的一方发：bot 的卡片，没有卡片时才是 Index；其余的照常进对话、算未读。带按钮的总会通知。规则在 `internal/app/issuenotice.go`
  mesh.peers() → { peers: [{ device_id, name, public_key, online }] }  需要 mesh；用户已配对且完全信任（role full）的其他电脑，不含只读设备、手机和本机窗口；online 为当前有连接
  mesh.send({ device_id, payload }) → { reply }  需要 mesh；payload 为任意 JSON（至多 64 KiB），经已认证的多设备通道送到那台设备上同名插件的 mesh.message，reply 是它的结果；设备不在、不是完全信任、没装这个插件或它没有 mesh 能力时报错。实现：`internal/mesh/pluginmsg.go`（remote.plugin.message）、`internal/plugins/sidecar/mesh.go`
  log(level, msg)
  pane.open({workspaceId, url}) / file.open({workspaceId, path}) / file.preview({workspaceId, path}) / pins.sync({workspaceId, rev, items}) → { ok, reason? }
                                           不需要能力，只对启用了本插件的工作区有效；语义同 3.1 bridge 的同名调用，file.preview 用登记了该扩展名的预览页在窗格里打开文件。缺 workspaceId 或参数不合法回 -32602
  preview.register({extensions, url}) → { ok, reason? }  扩展名须在本插件的 alcove.previews 里；边车重启或退出即作废
  插件的 MCP 服务器经 alcove-plugin/1（ALCOVE_PLUGIN_HOST/_TOKEN，令牌按插件与工作区发、Alcove 运行期间可重复握手、卸载即作废）调同样的 pane.open、file.open、file.preview、pins.sync，不带 workspaceId；标注发出后宿主在该连接上通知 pins.clear{ items }
插件提供（宿主可调）
  launchHook(ctx) → { env, profilePatch, provider?, claim? }   一期只应用 env、provider 与 claim；profilePatch 为保留字段，宿主忽略并在 plugins.log 记一条 warn。provider = { route, model }：SDK provider 路由名（由该插件装进 profile 的 bundle 挂载）与模型，只认有 provider_endpoint 的插件
  onWorkspaceEvent(evt)                    需要 workspace_hook：opened/closed/created/removed；通知，evt = { kind, workspace{ id, name, dir, profile } }。opened 在该工作区运行时启动时发一次（不是每条消息），closed 在运行时退出时发（空闲退出、崩溃、停止、移除工作区），removed 在 closed 之后
  onInboxInput{ id, text, ts }              需要 inbox；用户在该插件的对话视图里输入。插件落盘后应答 {}；宿主按 id 幂等重发（超时、断连、边车重启后），插件见重复 id 直接应答 {}；未应答的输入在视图标"未送达"。ts 为 RFC 3339 UTC
  onUiAction(contributionId, action, payload)
  onDeepLink(url)                          需要 deep_link
  onSessionIdle{ workspaceId?, runtimeId?, sessionId, text, error? }  session.prompt 的会话空闲（含其子代理）时的通知，地址与 prompt 一致，只带其中一个 id；text 为最后一个回合的最终回答，回合没正常结束（取消、出错）或运行时退出时带 error
  onTaskEdit({ id, change })              需要 task_source（ADE 增量，ADR 0008；M6 第二块已实现）；用户在面板上改了计划或点了按钮，宿主通知推这条任务的插件。change 恰是 { action: <按钮 id> }、{ executor: <kind> }、{ cancel: true }、{ order: <int> } 之一
  mesh.message({ from: { device_id, name, public_key }, payload }) → 任意 JSON  需要 mesh；请求，另一台完全信任的设备上同名插件 mesh.send 来的消息，结果原样作为对方的 reply；只收 role full、不是手机的已配对设备；不算远程控制，关了「允许远程控制」也照收（这时已信任的设备仍可直连进来，但这条连接上只认 remote.plugin.message；中继与打洞随「允许远程控制」关闭）
  onHook{ event, payload } → { decision?: "continue"|"deny", payload?, reason? }  清单 alcove.contributes.hooks 里不带 command 的事件：terminal.send、workspace.create.before、agent.launch.before、agent.prompt.before、agent.tool.before、editor.save.before 等待回答，workspace.create.after、agent.tool.after 为通知。只发给 alcove.profiles 含该工作区种类的插件，按包名依次处理，可改写各事件规定的字段；启动中最多等 10 s，每次最多 2 s；出错默认放行，onError 为 deny 时拒绝。字段表见 plugin-authoring.md「边车钩子」
  onClearPins{ workspaceId, items }        通知；边车经 pins.sync 给的标注随消息发出后，请插件清掉
  shutdown()
```

- ADE 增量·`task_source`（ADR 0008 设计第 1、2 节；M6 第二块已实现）。新能力，让插件向宿主的任务面板（3.4）推任务。来源有三个：宿主内置的"用户自己开的任务"，不经这个能力；`daily` 插件把成员的 bot（个人的与组织的引擎）手上的 Ticket、子 Ticket 和各自的执行者推进来；`cloister` 插件提供项目看板页，现有的 `local_task` 确认卡也挪进面板。
  - `tasks.upsert`：边车 → 宿主。`origin` 是插件自定的来源名，宿主据此在面板上分组；`parentId` 表示子任务；`workspaceId`、`worktree`（名字）、`executor`、`deliverable` 可选；`actions` 是面板上显示的按钮，`[{ id, label, style? }]`，`local_task` 确认卡和子 Issue 提议的确认、项目 Issue 的「开工」「改计划」「退回」都用它表达。`title`、`state` 必填。已定的取值与结构（原待定 3）：`state` 取 `proposed`（提议）、`planning`（规划中）、`awaiting_start`（待确认）、`queued`（排队）、`running`（进行中）、`waiting`（等你处理）、`done`（完成）、`failed`（失败）、`cancelled`（已取消）之一，未知值回 -32602；`deliverable` 为 `{ kind: "diff"|"files"|"pr"|"revision"|"text", summary, url? }`，url 只收 http/https，在系统浏览器打开；`actions` 至多 4 个 `{ id, label, style?: "primary"|"danger" }`（label ≤20 字、id 为 `[a-z0-9_-]{1,32}`）；`order` 为同级排序的整数；`editable` 为真时面板提供计划编辑（见下）；`detail` 为 ≤16 KiB 的 markdown；id 为 `[A-Za-z0-9._:-]{1,128}`，title ≤200 字，一个插件至多 500 条，`parentId` 必须是本插件推过的 id（否则 -32602），删父任务连带删子任务。宿主只在内存里保存插件推的任务；边车握手（启动或重启）时宿主丢掉它推过的全部任务，由插件在 ready 后重推；边车不在跑时它推的任务留在面板上，置灰标「来源离线」。
  - `tasks.remove`：边车 → 宿主，撤下一个任务。
  - `onTaskEdit`：宿主 → 边车的调用，发给推这条任务的插件。`change` 恰是四种之一：点按钮为 `{ action: <按钮 id> }`；计划编辑为 `{ executor: <kind> }`（换执行者）、`{ cancel: true }`（取消）、`{ order: <int> }`（调到目标序号）。「改计划」只是插件自定义的一个按钮 id，宿主不作特殊处理。结果 `{ accepted, reason? }` 表示插件是否转发了这次改动（不代表引擎采纳）：accepted 后面板把任务标为「已提交，等待采纳」，等它的下一次 upsert；30 秒（可经 app.Config 调）没有 upsert 显示「引擎尚未确认这项改动」；accepted:false 显示「未采纳：<reason>」。面板本地从不应用改动，计划以引擎为准：`daily` 边车把改动经新的宿主到引擎请求 `plan.update` 交给引擎，引擎采纳后经 `ticket.changed` 通知边车，边车再 `tasks.upsert`，面板随之更新。
  - 面板数据的来源：`daily` 的任务靠新的引擎到宿主通知 `ticket.changed`（Ticket、子 Ticket、Assignment 有变化时发给 `daily` 边车），边车据此调 `tasks.upsert`。宿主不读引擎的 SQLite，个人 bot 的工作区不复制，也靠这条通知。`ticket.changed` 与 `plan.update` 属于 Dovetail 的 `daily-tools` 宿主接口，不在 Alcove 的协议里，见 ADR 0008 设计第 1 节。
  - 与 `runtime_provider` 的关系：两者互相独立，一个插件可以同时持有。`task_source` 只管面板里有什么任务、怎样改计划，不起运行时进程；执行者由 `runtime_provider` 登记，Index 派活仍走 `task.start`（`task.launch`）。
  - 把关：`tasks.upsert` 与 `tasks.remove` 需 `task_source`，未授权回 `-32030`；`onTaskEdit` 只发给持 `task_source` 且推了这条任务的插件。

- 没有 `alcove.sidecar` 的插件只有运行时内能力与声明式 UI，不起子进程。
- `alcove.title`（显示名）与 `alcove.avatar`（包内 PNG 的相对路径，安装时校验路径不出包、以 `.png` 结尾）都可省略。持有 `inbox` 且带头像的插件在侧栏「助手」一组单独列出（头像 + 显示名），对话视图标题同样带头像；没有头像的仍按包名列在「更多页面」菜单里。
- 声明式 UI schema v1：`settings_page{ sections[]{ fields[]: text|textarea|secretRef|toggle|select|button } }`、`sidebar_item{ title, icon, viewId }`、`card{ title, body(markdown 子集), actions[]{ id, label, style } }`。实现：`internal/shell/declarative.go`、`plugins_view.go`。
  - `settings_page{ id, type, title?, submit?, sections[]{ title?, description?, display?, caption?, icon?, fields[] } }`；`submit: false` 去掉页底的"保存"（页面自己的按钮提交取值时用）；`display: "card"` 的段画成小卡片（`icon` 取侧栏图标名，`caption` 是标题下的短信息），排在其余段的框后面成网格；字段 `{ id, type, label, help?, placeholder?, value?, options?, style? }`。`text` 的 value 为字符串；`textarea` 同 `text`，画成标签在上、占满整行的多行输入框（长文本，如人设全文）；`toggle` 为布尔；`select` 的 options 为字符串或 `{ value, label }`，value 为选中项的 value；`secretRef` 的 value 只表示"已存过"（任意非空值），宿主不显示；`button` 的 style 为 `primary`/`danger`。未知字段类型宿主跳过。
  - settings_page v1.1（流式页面，实现：`internal/shell/declarative_flow.go`）：页面 `layout: "wide"` 占满整张纸（看板一类，最宽 1440），不再限在 760 的阅读宽度。段的 `display` 另可取 `hero`（页头：衬线大标题、`chips`、`description`，段内的 select 与按钮排在右侧，`caption` 作一行消息、按 `tone` 着色）、`lanes`（看板：`lanes[]{ title, tone?, empty?, count?, items[]{ id, title, caption?, person?, note?, tone?, chips? } }`，点条目等同按下 id 为 `items[].id` 的按钮，窄时换行）、`list` 与 `timeline`（`entries[]{ title, caption?, text?, person?, tone?, chips? }`；list 带人名首字的拱形头像，timeline 把条目串在一条线上、圆点按 `tone` 着色，`caption` 作时间）、`diff`（一个变更文件：`title` 为路径，`lines[]{ op: add|remove|context, text }` 等宽显示，按钮排在头部）。段的 `place: "main"|"aside"` 把段放进两栏，两栏出现在第一个 main/aside 段的位置，侧栏里的字段标签在控件上方；`chips[]{ label, tone? }` 是段标题旁的状态词。`tone` 取 `running`/`waiting`/`done`/`danger`/`accent`，其余为灰。select 字段的 `action` 在选项改变时作为按钮 id 提交（切换器不必再配按钮）。用到其中任何一项的页面走流式布局，其余页面照旧；旧宿主不认识这些字段时只画段的标题、说明和字段，看板与时间线会缺失，用到它们的插件须把 `alcove.host` 下限提到支持 v1.1 的版本。
  - 交互全走 `onUiAction(contributionId, action, payload)`：页面的"保存"按钮 action 为 `submit`，`button` 字段 action 为字段 id；两者 payload 都是 `{ values: { <字段 id>: 值 } }`，text 为字符串、toggle 为布尔、select 为 option 的 value。`secretRef` 只在用户输入了新值时出现，形如 `{ ref }`：明文由宿主存进系统凭据库（键 `plugin/<包名>/<字段 id>`），插件只拿到引用；之后 `keychain.ref(name)` 可取回同一引用，卸载插件时一并删除。插件在 onUiAction 里返回错误时，宿主在表单下显示。插件想刷新表单就 `ui.update` 整个贡献（用户有未保存的改动时宿主保留改动）。
  - `sidebar_item{ id, type, title, icon?, viewId? }`：显示在侧栏顶上的「更多页面」菜单；`viewId` 为 `inbox` 且插件持 inbox 时打开该插件的对话视图；为该插件某个 settings_page 的 id 时单独打开那一页（页名作标题，不带插件概况，顶栏可进插件详情）；否则打开插件详情页（其 settings_page）。持 inbox 而没有指向对话视图的侧栏项的插件，宿主自动加一个以包名末段命名的入口。
  - `web_page{ id, type, data }`（需要 web_page）：给 `contributes.pages` 里同 id 的网页提供数据，网页用 `alcove.page.data()` 读、`alcove.page.action(name, payload)` 发 `onUiAction`。网页由宿主在本机回环地址上从包内提供，禁止联网与跳转。实现：`internal/shell/extension_pages.go`、`internal/plugins/editorhost`；写法见 `docs/plugin-authoring.md`「插件网页」。
  - `inbox_intro{ id, type, title?, body?, suggestions?[{ label, text }] }`（需要 inbox）：对话视图为空时显示的开场——头像、标题、body（markdown）和示例卡片；点示例把 text 填进输入框（不直接发送）。对话开始后示例以小标签常驻在输入框上方。
  - 对话视图顶栏为插件的每个 settings_page 放一个按钮（按页标题），点开单独显示那一页，页顶栏有"回到对话"；看这些页时侧栏仍高亮该助手。
  - 新消息提醒：不在当前显示的对话视图里新到的条目（新 id，同 id 更新不算）计入该插件的未读数，显示在侧栏入口上，所有插件的合计显示在 Dock 图标上；打开对话视图即清零。窗口不在前台或看的不是这个对话时，再发一条系统通知（标题为插件显示名，卡片标题作副标题，正文为去掉 markdown 的前 200 字），点通知打开该对话视图。插件页超过 4 个时，对话视图和插件页的顶栏只显示前 3 个，其余与插件设置一起收进"更多"菜单。
  - 对话视图跨重启保留：每个插件一个文件（plugins/inbox/<包名>.json，普通插件最近 300 条，Index 最近 5000 条，另保留未送达的输入，含插件的消息、卡片和用户的输入）。重启后卡片只保留标题和正文、去掉按钮，仍在等用户的卡片由插件按原 id 重新投递恢复按钮；没送达的输入在边车回到 running 后按原 id 重发。卸载插件时删掉该文件。
  - `card{ id, type, title, body, actions[] }` 贡献固定显示在该插件对话视图顶部；按钮走 `onUiAction(contributionId=card id, action=按钮 id, payload={})`。
  - 对话视图的输入：每条输入生成一个随机 id 调 `onInboxInput`；15 秒内未应答或边车不在运行即标"未送达"，用户可重发，边车回到 running 时宿主自动按原 id 重发。

**边车运行（实现：`internal/plugins/sidecar`；e2e：`e2e/sidecar_test.go`）**

- 拉起：可执行文件取 `storeDir` 下的 `alcove.sidecar[<GOOS>]`；`alcove.sidecar.node` 的边车用 Alcove 的 Node 跑那个脚本，工作目录为脚本所在目录；仅未完成迁移的旧记录回退到包仓 profile 的 `node_modules/<name>/`。工作目录为其所在目录，独立进程组（Windows 按进程树结束，macOS 按进程组结束）。包里缺当前平台的边车即安装被拒（`sidecar` 问题）。宿主解包保留执行位，不复制归档扩展属性；第一方边车仍用 Developer ID 签名，社区包至少要 ad-hoc 签名（Apple Silicon 不跑未签名代码，Go 链接器默认会 ad-hoc 签）。
- 握手：宿主发请求 `hello{ protocol, alcoveVersion, dshVersion, grantedCaps[] }`，插件以结果 `ready{ name, version, uiContributions[] }` 应答；10 秒内未应答、`name` 与包名不符、或 ready 里的界面贡献未获授权，都算握手失败。
- 把关：通过 runtimeId 调用会话方法需 `background`，工作区形式的 `session.prompt`、`session.cancel` 需 `workspace_session`（只对自己 attach 的工作区，或用户经 task.start 同意过的那个会话），`task.start` 需 `workspace_task`，`runtime.registerLaunchHook` 需 `runtime_launch_hook`，`runtime.ensure` 需 `background`，`inbox.post` 需 `inbox`，`plugins.*` 需 `plugin_install`，`browser.*` 需 `browser`，`personal.history` 需 `personal_history`，`mesh.peers`、`mesh.send` 需 `mesh`（`mesh.message` 只发给持 `mesh` 的同名插件），其余 `personal.*` 需 `personal_context`；界面贡献 `settings_page`、`sidebar_item` 需同名能力，`card`、`inbox_intro` 需 `inbox`；`ui.update` 只能改自己登记过的贡献；ready 里带的贡献在握手结束时登记，握手结束前到达的 `ui.update` 会等到握手结束再处理。设置命名空间：插件拥有与包名同名的命名空间及其下 `<name>/...`；`policy` 段人人可读，只有 `policy_write` 可写；其他插件的命名空间一律拒绝。
- 错误码：`-32030` 能力或命名空间未授权；`-32031` 宿主暂未提供该服务（如 `keychain.resolveForRuntime`，随凭据 PR 提供）；`-32032` 宿主拒绝，原因要人去改（如 `worktree.commit` 时 worktree 的 HEAD 不在任务分支上、又接不回来），原样重试没有用，消息是给人看的原因和做法；`-32602` 参数错误；`-32601` 未知方法。`log` 既可作请求也可作通知。
- 拉起钩子：每次拉起 dsh 前按插件名顺序调用已登记插件的 `launchHook(ctx{ workspaceId, profile, cwd })`，每个限时 3 秒；失败、超时或想设置保留变量（`ALCOVE_*`、`DSH_HOME`）的钩子被跳过并记日志，不阻塞拉起。例外是归插件的工作区（`workspace.attach`）：只用 owner 钩子给的 provider 路由与模型，不注入个人凭据；owner 的钩子失败、超时或没给 provider 时拒绝拉起，绝不退回个人凭据；拉起期间归属若被 attach/detach 改变，拉起后按新归属核对，不符就停掉重拉。owner 插件被卸载后工作区保留归属并拒绝拉起（文件夹里可能有组织数据），提示重装插件或移除工作区。个人工作区忽略钩子给的 provider。
- 认领：插件用 `runtime.ensure` 拉起自己的 profile 时，钩子的 ctx 是 `{ plugin, profile, cwd }`（没有 `workspaceId`）。有 `provider_endpoint` 的插件可以认领这个运行时：回 `provider`，或回 `claim: true`（认领但这次不给路由，例如策略不允许）。被认领的运行时只按认领者的路由与 env 拉起（`runtime.ensure` 给的变量放在最后），不注入个人凭据，没给路由就拒绝拉起。Index 认领者提供 PRECINCT_GATEWAY_URL 时使用 3.1 的组织网关转换和 custom 路由。认领记在数据目录的 `runtime-claims.json`；之后认领者的钩子失败、超时、边车没在跑或插件已卸载都拒绝拉起，绝不退回个人凭据；认领者正常应答而不再认领，才放回个人凭据。不止一个插件认领、或别的插件想接走已被认领的运行时，都拒绝。归属一变（认领或放回），已在跑的运行时不论忙不忙都停掉。首个用例：`cloister` 插件认领 `daily` 插件的 bot 引擎（组织成员的 bot 工作区归组织，走组织网关）。
- 常驻：Alcove 运行期间边车一律常驻，宿主不按空闲停边车；`background` 授权 `runtime.ensure` 及按 runtimeId 寻址的会话操作。有插件声明 `background` 时，关窗口最小化到托盘（Windows）/ 菜单栏（macOS），边车继续跑（D3 界面实现）。
- 停止：`shutdown` 请求后等 3 秒，再结束整个进程树；插件登记的界面贡献与拉起钩子随之撤销。边车每次重新拉起时撤销它登记的预览页。
- 标注归属：一个工作区同一时间只有一个来源的待发标注（运行时、边车或 MCP 服务器）；别的来源还有没发出的标注时，插件的 `pins.sync` 回 `{ ok: false, reason }`，发出后就可以接手。
- 崩溃限频：未经宿主要求的退出（含握手失败）算一次崩溃，按 1 s、2 s、4 s… 退避重启；10 分钟内满 3 次即停在 `crashed`，插件页显示最后错误与 stderr 尾部，用户手动启动时清零计数。

### 3.3 profile 组装（首期）

个人工作区 profile = sdk 模板（`--from-default-profile sdk`，含 `dsh-base` 与 `dsh-sdk-app`）+ `@precinct/alcove-bridge` + 用户添加的 bundle + `alcove.profiles` 含 `personal` 的已启用插件包。插件声明的其它 profile（如 `daily`）不存在时按同样的 sdk 模板 + 桥接先建好再装插件。新建工作区时把已装的 personal 插件补进去；移除工作区时删 profile 并从插件记录里去掉。实现：`internal/profile`、`internal/app`；e2e：`e2e/app_test.go`。全部经 `dsh plugin` 写入 `dsh.profile.bundles`，之后执行 `--dump-config`，失败则回退上一版 profile 并提示。Alcove 不直接改写 profile 的 `package.json` 或 `node_modules`。

### 3.4 任务面板（ADR 0008；M6 第二块已实现面板、计划编辑与审批收件箱，组织工作区执行者与 diff 查看在后面的块）

本节是 [ADR 0008](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0008-three-tiers-and-alcove-as-ade.md) 决定 6 到 8 与设计第 1 至 6 节在 Alcove 侧的设计；M6 第二块已实现面板本身（侧边栏「任务」，第一组「我开的任务」，之后每 (插件, origin) 一组，子任务按 `order` 排；行内有标题、状态、执行者与模式、工作区、worktree、actions 按钮、deliverable 摘要与链接、可展开的 detail；点内置或 task.start 任务打开它的会话）、editable 任务的计划编辑（执行者下拉、取消、上移下移）、以及「等你处理」里各运行时审批与提问标注任务标题、执行者与 worktree 分支。面板在核心里（`internal/shell`），不是插件贡献的声明式页面；它接宿主内置的任务、`task_source` 插件（3.2）、worktree 与运行时（3.1）。引擎里的子 Ticket、`plan.update`、`ticket.changed`、`task.launch` 在 Dovetail 一侧的改动，以及 Cloister 一侧的改动，不在本文范围，见 ADR 0008 设计第 1、7 节。

- **三个来源**：
  - 宿主内置：用户自己在 Alcove 里开的任务，用户直接选执行者。裸装只有这一个来源：没有 Index（它在 `daily` 插件里），所以没有计划与子任务。
  - `daily` 插件：成员的 bot（个人的 `bot/` 与组织的 `bot-org/` 引擎）手上的 Ticket、子 Ticket 和各自的执行者，数据靠 `ticket.changed`（3.2）。
  - `cloister` 插件：项目看板页；现有的 `local_task` 确认卡挪进面板。
  面板按 `origin` 分组，`parentId` 把子任务挂在父任务下。每个任务显示来源、状态、执行者与模式、所在 worktree。
- **按钮**：任务上的 `actions` 在面板里画成按钮，`local_task` 确认卡和子 Issue 提议的确认都用它表达。点击经 `onTaskEdit{ id, change:{ action } }` 发给推这条任务的边车（`cloister`），由它处理。
- **任务记录**：内置任务沿用 `tasks.Task`（现状：`ID`、`Title`、`Source`、`Runtime`、时间，挂在工作区下，`tasks.json` 的 `Workspaces` 映射），加上执行者与 worktree。插件推来的任务以来源为准，计划以引擎为准，面板不自存；宿主不读引擎的 SQLite。宿主重启后面板怎么恢复，待定。
- **计划可见可改**：计划（子任务、各自的执行者、依赖、状态）以引擎为准。面板把 `daily` 推来的计划画出来，用户可以改：换执行者、取消子任务、调顺序。改动经 `onTaskEdit` 给来源插件，再转给引擎；引擎采纳后发 `ticket.changed`，面板随之更新，宿主本地不改。
- **开工确认**（ADR 0008 决定 3）：项目 Issue 的 Ticket，Index 做完计划后停在「待确认」（Cloister 的 Issue 状态机在已分派与进行中之间加了这一态），面板上显示计划，并提供「开工」「改计划」「退回」三个按钮，用 `tasks.upsert` 的 `actions` 表达，点击经 `onTaskEdit{ id, change:{ action } }` 发给推这条任务的边车（`daily`）。本人点了「开工」之后才拉起 Worker，在此之前引擎不派，所以没有执行者被拉起；「退回」让 Issue 回到待分派。这一关对每个项目 Issue 都有，面板和设置里都没有关掉它的开关。确认这一关由引擎与 Cloister 把守，宿主的 `task.start` 复核只有下面那两件事，不核对 Ticket 是否已确认。主力在云端时，确认在客户端或企微的卡片上做，不在这个面板里。
- **派执行者**：Index 经 `task.launch`（宿主侧是 `task.start`，3.2）带 `executor`、`worktree` 拉起子任务。宿主核对执行者是否已登记（内置 dsh/index 或已登记的 runtime_provider），做不到回 `accepted: false` 并带原因（"执行者 <kind> 未登记"，不问用户，永不降级），Index 换一个或请人决定；只读要求的复核在第四块。`task.start` 还可带 `workspaceId`——仅当它是调用者自己的组织工作区：免确认卡，启动时按组织钩子复核（只读、封锁），拒绝回 `accepted:false`；`branch`（`^issue-[A-Za-z0-9._-]{1,64}$`）把本地分支定为 `alcove/<branch>`，仍在 refs/heads/alcove 下。`worktree` 是名字（`[a-z0-9][a-z0-9-]{0,63}`），身份为 (插件, 工作区, 名字)，首次建在 `<数据目录>/worktrees/<工作区 id>/<插件 slug>--<名字>`、分支 `alcove/<插件 slug>--<名字>`（与路径末段同名，两个插件的同名 worktree 不撞分支），记在授权文件里；之后的同名 task.start 复用它（后一个子 Ticket 接着前一个的活），结果带 `worktreePath` 与 `branch`。`reuseOf`（本插件已被接受的 task.start 的 id，其工作区还在）跳过确认卡沿用它的工作区：同一个 Ticket 第一次拉起时由用户确认工作区，之后子 Ticket 沿用，不再逐个确认。`layerFrom`（本插件同一工作区里已被接受的 task.start 的 id）：工作区开会话层时，新任务的会话层从那个任务会话层的最新提交接着改，开层时把文件夹现在的样子（新基线）三方合并带入；两边冲突或那个会话层已删时从文件夹重新开层，会话记录里记 `layer` 事件 `{kind: "carry", from, result: carried | fresh, message?, conflicts?}`（ADR 0015 决定 7：文件类 Issue 批准冲突后在新基线上重做）。工作区不是 git 仓库或本机没有 git 时不建 worktree，任务跑在工作区目录、按工作区 FIFO 排队；复用同一 worktree 名字的任务同样排队。持位者的会话空闲时（现有的 onSessionIdle）放位，首个提示由宿主暂存，task.start 立即回 accepted。
- **拆分与升级**：Index 可以把子任务升级成子 Issue 派给别人。bot 发不出 explicit 请求（Cloister PRD F9），所以子 Issue 落在"提议"，由成员本人在面板或看板上点确认后才派出（ADR 0008 设计第 7 节）。在面板上，提议是一个带 `actions` 确认按钮的任务，点击走 `onTaskEdit`。
- **审批收件箱**：汇总所有执行者的审批与提问。现状是审批与提问（`alcove-bridge/1` 的 `approval.ask`、`questions.ask`）在各任务的对话视图里弹卡，「等你处理」页（`internal/shell/waiting.go`）汇总要用户确认或回答的事；收件箱在这个基础上把各执行者（dsh、Index 运行时、Pi、Codex、`claude-code`，含本机模式）的都收到一处，每条标明任务、执行者、模式与 worktree。每个决定仍追加到 `decisions.jsonl`（3.1）。回连失败时，托管模式与内置运行时一律不放行；本机模式见 3.1"native 的审批"。
- **diff 查看**（M6 第三块已实现）：任务视图菜单与面板行（内置任务，以及 worktree 名字能解析到该插件在该工作区的 worktree 的插件行）都有「查看改动」。只读，在界面线程之外用本机 `git` 算：已跟踪改动是 `git -C <worktree> diff --no-color --find-renames <base>`（base 即 Info.Base，覆盖分支上的提交加未提交的已跟踪编辑），未跟踪且未被忽略的文件（`ls-files --others --exclude-standard`，依赖链接经 info/exclude 排除）按新增文件显示（自行构造 added-file hunk，两个平台一致）。查看器列出每个文件的状态（新增/修改/删除/重命名）与 +/- 行数，再逐文件显示 unified diff（增删行按主题色着色）；单文件超过 5000 行 diff 或总量超过 2 MiB 该文件显示「文件太大，未显示」，二进制文件显示「二进制文件」。头部显示分支、基线短 SHA 与是否有未提交改动，有「刷新」，「合并到工作区」也从这里可达；worktree 文件夹不在时报与拉起相同的错误。不建 worktree 的任务（非 git 目录、没有 `git`、或没勾选）看不到 diff，显示「这个任务没有独立 worktree，看不到 diff」（原待定，已定）；现有的"任务改动的文件"（3.2 预览一条）是从工具调用里取的，不是 diff，两者并存。
- **组织任务的执行者**（ADR 0008 决定 8）：组织任务指工作区归 `cloister` 插件的任务，可以用内置运行时和任何已登记的托管模式执行者，不能用本机模式。`executors.local.enabled` 仍是总开关（PRD F7），关掉后本机不能执行任何任务。宿主的约束（3.1）：内置运行时与托管执行者走拉起钩子给的组织网关路由，模型流量经过 Gatehouse；本机模式不拉起；工作区只读期间以只读方式拉起；`PRECINCT_ORG_BLOCKED` 时拒绝启动；不碰个人凭据；做不到只读的执行者，只读期间不在组织工作区里拉起。
  - `task.start` 带 `executor` 时核对执行者是否已登记、是不是本机模式、能否满足只读要求，做不到回 `accepted: false` 并带原因，不降级成别的执行者。界面的执行者选择里，组织工作区的本机模式置灰并写明「组织工作区的模型调用要经过组织网关，本机模式不支持」；只读期间做不到只读的执行者也置灰并写明原因。
  - 为什么不让本机模式进组织工作区：本机模式的执行者用用户自己的订阅，模型流量不经过 Gatehouse，不做脱敏，组织的审计里也没有，组织管不住。ADR 0008 原本把它当作已知取舍放开，实现时改为在宿主拒绝；以后要放开，得先有能让组织管住它的办法（白名单或经网关的本机模式）。个人任务本来就不受组织策略约束。
  - 现状是 `app.localEnabled` 只读 `executors.local.enabled` 一个布尔，读不出或解析失败按禁用处理；这一条不用改。
- **工作区对应**（ADR 0008 设计第 6 节，Alcove 侧）：代码类 Issue，`cloister` 插件让成员把项目绑定的仓库对应到本机的一个组织工作区（一份 clone），Worker 在其中的 `issue-<id>` worktree 和分支上干活；推送由 `cloister` 插件用 org_token 换短期 git 令牌，经 git 代理只推 `issue-<id>` 分支，令牌不进执行者的环境。文件类 Issue，项目工作区以只读方式拉到本机，Worker 改的是一份副本，交付时由 `cloister` 提交为待定 revision。Alcove 要做的是在组织工作区里建 `issue-<id>` 的 worktree，并让 `cloister` 插件能找到它去推送（待定第 4 条）。

**待定**（ADR 0008 没有说明、实现前要定的事；ADR 自己的待定，如知识分级，不在此重复）：

1. （已定）只读：执行者在 `runtime.register` 用 `readOnly` 声明能做只读；只读期间就是组织钩子给 `PRECINCT_READ_ONLY=1` 的时候（宿主注入 `ALCOVE_READ_ONLY=1`，本机模式也注入——它不吃钩子其余变量，但这一个是宿主自己给的）；本机模式的 Claude Code 以 `--disallowedTools Edit Write NotebookEdit Bash` 加权限 MCP 全拒实现只读，Codex 用 `read-only` 沙盒。
2. （已定）翻译表：`PRECINCT_GATEWAY_URL`（补 `/v1`）→ `ALCOVE_CUSTOM_BASE_URL`，`ALCOVE_CUSTOM_API=openai-completions`，route.Model → `ALCOVE_CUSTOM_MODEL`，`PRECINCT_GATEWAY_TOKEN` → `ALCOVE_CUSTOM_API_KEY`，`PRECINCT_CREDENTIALS_FILE` → `ALCOVE_CUSTOM_API_KEY_FILE` 且 `ALCOVE_CUSTOM_API_KEY_REF=PRECINCT_GATEWAY_TOKEN`（令牌在该文件里换新，适配层按请求重读），另加 `ALCOVE_CUSTOM_HEADERS={"X-Gatehouse-Source":"alcove"}`；initialize 的 provider 为 `custom`、model 为 route.Model。不用 `ALCOVE_ROUTE_PATCH`。
3. （已定，见 3.2 `task_source` 一条）`state` 九个取值含 `awaiting_start`「待确认」、`deliverable` 的结构、`change` 恰为四种之一、「改计划」只是插件自定义按钮、引擎不采纳时面板显示「未采纳：<reason>」或超时显示「引擎尚未确认这项改动」、宿主重启后面板靠边车握手后重推恢复（宿主只存内存）。
4. worktree（第一块已定并实现的部分：被忽略的依赖目录 `node_modules`/`.venv`/`venv` 做符号链接、`.env*` 拷贝，见 3.1；取消、崩溃、工作区被移除时的回收——删除任务拒绝未合并、丢弃用 force，移除工作区删干净已合并的、其余留盘并记日志）：非 git 目录里"按顺序执行"是调度规则，键相同的两个任务由谁排队（第二块）；`cloister` 插件推送时怎么拿到 worktree 的路径。
5. `onWorkspaceEvent` 的 opened、closed 在一个工作区有多个进程时怎么发（第一块定为：照旧按进程各发一份，事件的 workspace 视图加可选 `worktree` 绝对路径）。

### 3.5 Agent 管理与切换 Agent 继续

- 目录（`internal/agents.Catalog`）：Claude Code、Codex、Gemini CLI、Qwen Code、GitHub Copilot CLI、OpenCode、Crush、Amp、iFlow CLI（npm）；Kimi CLI、Aider（uv tool）；Goose（brew）；Cursor Agent、Droid（官方安装脚本，Windows 上不提供）。`ID` 就是命令名，也是终端会话的 `Program`。
- 目录现有 48 种（`catalog_extra.go` 补上其余的）。支持 ACP 的（`Agent.ACP`）默认用原生对话（`View == "acp"`，`internal/core/acp`）：低于 `MinVersions` 的新会话改用终端并说明原因；启动时把会话设成会先询问的权限模式（`AskMode`），设不成就不启动；授权请求同时出现在会话页、「待处理」和手机上，先答者胜，手机只有允许一次与拒绝。ACP 会话只在开着的应用里跑，不交给常驻宿主。
- 状态钩子（`termsess.ChangeStatusHooks`）：用户点两次才写进各工具自己的配置，写前备份、保留别的内容，只报告运行、等待和结束。
- 检测：先跑一次登录 shell 的 `env` 取 PATH（fish 的 `$PATH` 是列表，`env` 里各 shell 都是冒号串），在其中找每个命令；找到的并行跑 `<命令> --version`（10 秒超时）取版本；同时问 `npm ls -g --depth=0 --json`、`uv tool list`、`brew list --formula -1` 装了哪些包。包管理器列出了它的包才算「可一键管理」，才给「更新」「卸载」；别处装的（官方脚本、手工）只显示路径和提示，Alcove 不删。子进程的环境同终端会话：去掉 `ALCOVE_*` 与 `*_API_KEY`。
- 安装、更新、卸载：在登录 shell 里跑包管理器命令（`npm install -g <包>@latest`、`npm uninstall -g <包>` 等），加 `CI=1`、`npm_config_yes=true`、`HOMEBREW_NO_AUTO_UPDATE=1`、`NONINTERACTIVE=1` 不让它停下来问；同一时刻只跑一个；页面显示最后 12 行输出与失败原因，结束后重新检测。卸载要点两次。
- 调度：新建任务的运行时菜单与工作区的「新会话」列出检测到的 Agent（检测没完成前先列 Claude Code 与 Codex）。Claude Code、Codex 照旧有对话视图（转录与 hooks）；其余 Agent（`termsess.Rich` 为假）只有终端视图，不读转录、不挂 hooks，组织工作区只读期间不拉起。首条消息：目录给了 `Prompt` 的放上命令行（如 `gemini -i <消息>`、`opencode --prompt <消息>`），没给的等屏幕画出来且 1.5 秒不变后粘贴。
- 切换 Agent 继续：个人与组织工作区里用户自己的任务都可以（插件发起的任务、正在终端里人工接手的、旧会话、远程设备上不行）。入口是任务输入框下方的运行时标签，终端会话在「更多」里。目标是就绪的运行时或已装的 Agent。正在启动或停止的任务不能切换。宿主先停掉原来的：终端挂断，等它的进程真的退出（忽略 SIGHUP 的程序约 2 秒后连同进程组被强制结束，`progstatus.Conn.Close`；10 秒内没退出就不交接）；转成任务的终端在那个任务执行时不能切换；正在跑的回合先取消，等会话确认这一轮结束（最多 30 秒）才继续，取消失败或超时就不交接、原任务复原。同时把 `tasks.Task.HandedTo` 记为 `-`，后台生成交接说明，再在原任务的 worktree（没有就是工作区目录）里起新任务，`HandedFrom` 指回原任务，`HandedTo` 改成新任务 id。用了会话层（ADR 0015）的任务交给运行时时，新任务的会话层接着原任务的会话层（`Layers.Carry`）；交给终端里的 Agent 时，原任务还有没合回文件夹的改动（有一轮没结束或没合回）就不让切；正在跑的先取消，等这一轮结束并合回文件夹再起终端 Agent，等不到就不交接。从任务「在终端里打开」的终端被切换时，那个任务一起记为已交接（挂断终端会还回它的接手，不能让它重新收消息）。原任务从此拒收输入，宿主对手机发来的消息也拒收（`app.ErrHanded`），手机快照里的 `handedTo` 让输入框停用；界面提示「已经切换给 X 接着做」；重启时还是 `-` 的复原为空。两个任务共用 worktree，删除时按已有规则保留到最后一个引用它的任务被删。
- 交接说明（`agents.Handoff.Brief`，不超过 24 KiB）：任务标题、原 Agent 与新 Agent、工作目录、要求先看目录现状（以目录为准、不重做不回退）、`git status --short`／`git diff --stat HEAD`／最近 5 条提交，以及之前的对话（用户原话保留、助手回复与工具调用截短；放不下时保留第一条用户消息和最近的部分）。原来是只有终端视图的 Agent 时，用它终端屏幕上的文字代替对话。
- e2e：`internal/shell/agents_e2e_test.go`（假登录 shell、假 npm、假 qwen 与 faketerm 的 claude；报告 `e2e/report/agents.md`）。

### 3.6 对话回退与分叉

- 范围：本机个人工作区里用户自己的 Index 任务。dsh、Pi、Codex 等插件运行时的协议没有截断或复制会话的方法，终端会话的记录归那边的程序管；这些任务和组织工作区、插件发起的、交接过的、远程设备上的任务都不显示入口，`/side`、`/btw` 原样交给运行时。
- 截取：`App.PlanChat` 把界面上的用户消息逐条与 Index 的 `events.jsonl` 对上，在某条用户消息之前切开，前半段原样作为新会话的日志（工具结果、压缩检查点都在）。对不上就拒绝。会话总是换新 id，因为运行中的 Index 进程记得旧会话。回退用新任务顶替原任务（保留 worktree、置顶与状态），分叉新增任务并以 `forkedFrom` 指回原任务，两者共用目录或 worktree。
- `/side`、`/btw`：从最近一条已完成的回复分叉，把后面的文字作为第一条消息发给新任务。原任务正在回答时也能用。
- 文件快照（`internal/core/chatcheckpoint`）：每条 Index 消息发送前保存一次，最多等 5 秒，失败不影响发送。Git 工作区用自己的索引把原始字节写成 `refs/alcove/checkpoints/*` 下的提交，不经过滤器，不动 HEAD 和用户的暂存区；被忽略的文件不保存也不还原。其它文件夹按内容哈希存在数据目录 `chat-checkpoints/` 下，跳过 `node_modules`、`.venv` 和内嵌仓库。大小和时间没变的文件不重读。上限 5 万个文件，Git 工作区 1 GiB，其它文件夹 256 MiB。单个超过 50 MB 的文件不进快照（Git 工作区只跳过未跟踪或已改的大文件），还原时不会删除或覆盖它们；确认还原的界面会提示超过 50 MB 的文件不会还原。其它文件夹的快照总占用上限 2 GiB，超过时从最旧的删起，最新一份保留。每个目录留最近 50 到 60 份，删除 worktree 或移除工作区时清掉。
- 还原：先列出改动供确认，写每个文件前再核对它没有变；原文件先备份到 `chat-checkpoints/<目录>/recovery/`（留最近 10 份），更新任务失败时放回。同一目录或互为上下级的目录（跨所有工作区，解析链接后判断）有别的任务在跑、Git 索引被锁、路径被链接或目录占用时不还原。还原期间手机发来的同目录任务消息返回「正在还原文件，请稍后再发」。同目录或互为上下级的目录有别的任务在跑时发出的消息和运行中插入的消息没有快照。

## 4. 里程碑与任务

- M0（验证周，已单列）。macOS 补测：在 Mac 基线机重跑验证周第 1、2 项（MyGo 冷启动与内存、中文输入法、dsh 安装与插件链路、SDK 回合），并核实 dsh 在 macOS 上的沙盒行为。
- M1 骨架（2 周）：MyGo 窗口 + 工作区列表 + 拉起 dsh + 对话视图渲染消息与工具调用；凭据管理；空闲退出。验收 A1 的前半段。
- M2 完整对话（2 周）：审批卡、提问表单、子代理、会话列表与续跑、模型/思考强度选择；运行时面板；诊断包。验收 A1、A4。
- M3 profile 与 bundle（1 周）：npm/.tgz 添加、校验、回退。验收 A2。
- M4 插件宿主（3 周）：dsh 插件包安装链路、宿主扩展协议 v1、能力授权、声明式 UI、签名、崩溃限频、卸载；策略段读取；提供最小样例包（空组合包 patch + Go 边车）与 SDK（`alcove-plugin-go` 小包，仅 RPC 封装）。验收 A3。
- M5 安装与更新（2 周）：两平台完整构建打包、签名、macOS 公证。验收 A5（安装包）。自动更新自 0.1.1 起启用，0.1.6 起更新源为 precinct-alcove 的 Release。
- M6 ADE（ADR 0008，0.1.7 发布，余项见下面各块；原估约 12 周，单人全栈节奏。只算 Alcove 侧。`daily` 与 `cloister` 插件接 `task_source`、引擎的子 Ticket、`ticket.changed` 与 `plan.update`（ADR 说这是这次改动里工作量最大的一块）、Cloister 服务端、`claude-code` 与本机模式执行者的边车和驱动、各适配层的只读与拦截（按 ADR 0007 的先例应在 `precinct-runtimes`，ADR 0008 没指定）都在各自仓库计）。验收 A6、A7（PRD 7）。分块：
  - 任务模型与 worktree（3 周；按需 worktree、合并/丢弃、依赖链接与 `.env` 拷贝、Codex 可写根注入、作曲器开关与任务视图合并按钮已实现，余 `task.start` 携带 `worktree` 与非 git 目录顺序执行在第二块）：进程键改为 `(profile, worktree, Kind)` 与几处代码点，内置任务记录加执行者与 worktree，worktree 的建、归档与可写范围（各运行时的审批规则认 git 公共目录里的 `objects/`、`refs/`、`logs/`、`worktrees/<名字>/`），非 git 目录顺序执行。
  - `task_source` 与任务面板（3 周；`tasks.upsert`/`tasks.remove`/`onTaskEdit`、父子任务与上限校验、计划编辑与「已提交，等待采纳」反馈、边车重启重推、离线置灰、`task.start` 的 `executor`/`worktree`/`reuseOf`、非 git 与同 worktree 的 FIFO 排队、审批收件箱标注已实现；`local_task` 卡与子 Issue 提议、开工确认按钮随 `daily`/`cloister` 插件接入）：三个来源与父子任务，计划显示与改动，`local_task` 卡、子 Issue 提议与项目 Issue 开工确认（「开工」「改计划」「退回」）的按钮，审批收件箱。
  - diff 查看（1 周；已实现：查看器、文件状态与行数、二进制与超限占位、刷新与合并入口，见 3.4「diff 查看」）。
  - 本机模式与组织工作区的执行者（4 周）：宿主侧已实现——`mode`/`readOnly` 登记，本机模式的拉起（不注入 SOUL 与钩子变量），`task.start` 的复核（已登记、能否满足只读）与只读方式拉起，把钩子的 `provider` 翻译成 `ALCOVE_CUSTOM_*`（不用 `ALCOVE_ROUTE_PATCH`），放开组织工作区。precinct-runtimes 侧：codex-native 登记与只读、pi 只读已实现；Claude Code 权限 MCP 工具适配（`@precinct/claude-code`）待做。
  - 验收（1 周）：A6、A7，两台基线机各跑一遍。现状：A6 在 macOS 上通过（`e2e/ade_test.go`，报告 `e2e/report/ade.md`；本机模式执行者用假运行时，越界写入的审批由 precinct-runtimes 里真实 Codex、Claude Code 适配层的测试覆盖）；A7 的放开组织工作区、只读与总开关由 `e2e/executors_test.go` 覆盖（它的假插件不是 `cloister`，归 `cloister` 时拒绝本机模式这一条还没有 e2e）；Windows 基线机未跑。

  并行两人（任务模型与面板一人，本机模式与组织工作区的执行者一人）约 8 周。动手前先实测 worktree 与沙盒、审批的相互作用（见 6 的风险）和 Claude Code 的权限 MCP 工具，结果可能改变上面的分块。
- 各里程碑的验收在 Windows 与 Mac 两台基线机上都跑，平台差异（凭据库、数据目录、进程树、输入法）随所在里程碑做，不单列。
- 合计约 10.5 周（不含 M6），单人全栈节奏；并行两人可压到 7 周（UI 与 runtime/plugins 分开）。

## 5. 测试策略

只做端到端：`e2e/` 下用 Go 驱动真实安装包与真实 Index（dsh 运行时插件另有 `-tags 'e2e dsh'` 套件；模型端点用本地假服务返回固定回复与工具调用），覆盖 A1–A5（ADE 增量另有 A6、A7，现状见 4 的 M6 验收块，假的 `codex`、`claude` 放在 PATH 上），每次产出 Markdown 报告与截图到 `e2e/report/`，报告即验收工件。不写单元测试。

## 6. 风险与对策

- MyGo 原生模式成熟度：按验证周结论决定页面级 webview 回退范围。
- dsh rc 版本破坏性变更：锁版本；升级只在发版窗口，并重跑 e2e。插件包的兼容性统一由 `engines.dsh` 兜底，升级 dsh 时先跑 Dovetail 全部包的安装校验。
- 声明式 UI 表达力不够：首期只承诺三类贡献，插件更复杂的视图走通用对话视图的卡片。
- Node 便携版的杀毒软件误报：安装包整体签名，首批客户终端加白名单，文档写明。
- macOS 公证与 hardened runtime：随包 Node 缺 JIT entitlement 会直接崩；dsh 与 pnpm 在包内写文件会破坏签名，所以 dsh home 与 profile 一律放 `<数据目录>`，`.app` 内只读。发版流水线需要 Apple Developer ID 证书与公证账号。
- macOS 上 dsh 的沙盒实现与 Windows 不同（验证周补测），审批与提权行为以实测为准，e2e 的提权用例按平台写。

ADE 增量的风险（ADR 0008，实现前列出；worktree 的依赖链接与 `.env` 拷贝已在 0.1.7 处理）：

- worktree 与沙盒、审批的相互作用：ADR 把可写范围定为 worktree 加 git 公共目录里的 `objects/`、`refs/`、`logs/`、`worktrees/<名字>/`，但这几个目录是所有 worktree 共用的：能写 `refs/` 就能改主仓库任何分支的指针，能写 `objects/` 就能动整个对象库，隔离只到 worktree 的工作文件为止。每种执行者（dsh 与 Index 运行时的审批规则、Codex 的沙盒可写根、Claude Code 的权限规则）还各有落实办法，托管与本机模式也不同。这是推断，没实测；M6 动手前在两个平台上对各执行者测一遍。
- worktree 里只有被 git 跟踪的文件：`node_modules`、`.env`、构建产物等被忽略或未跟踪的东西不在新 worktree 里，任务可能跑不起来；每个 worktree 各装一份依赖也吃磁盘与时间。是否从主工作区带过去、带哪些，待定。
- worktree 残留：归档时没有未提交或未合并的改动才删，有的保留并标出（ADR）；取消、崩溃、工作区被移除时没有规定。保留下来的堆在 `<数据目录>/worktrees` 下吃磁盘，这个目录不属于任何工作区，移除工作区时要不要清理待定。
- 每任务一个进程：并行任务多了，内存与进程数叠加，基线机（8 GB）上要有并行上限；10 分钟的默认空闲退出下，空闲进程也会堆着。上限与回收策略要靠 M6 的实测定。
- 非 git 目录顺序执行：不并行，也没有 diff 基线；一个长任务会挡住同一工作区后面的任务，面板上要能看出任务在排队。
- 组织工作区放开所有执行者：不设白名单后，组织任务可以用任何已登记的执行者。网关路由、只读、`PRECINCT_ORG_BLOCKED` 这些约束现在只有 dsh 的 `platform-core` bundle 实现；其他执行者的适配层要各自实现只读（做不到的在只读期间不拉起），Index 运行时现有的"遇到组织变量就拒绝启动"要改；宿主翻译钩子路由出错会让流量绕过网关或拿不到路由。宿主怎么知道执行者能否只读见 3.4 待定第 1 条，没定之前这一关只能靠各适配层自己做到、发版前的测试把关。
- 本机模式下审批可能被执行者自己的配置绕开：Alcove 给最严参数（Codex 的 `workspace-write` 加 `on-request`，Claude Code 的 `--permission-prompt-tool`），但用户家目录里的 `~/.codex`、`~/.claude` 可能放得更宽，Alcove 只能保证收到的请求都进收件箱（ADR 0008 设计第 3 节）；Claude Code 的权限 MCP 工具由宿主提供，连不上时一律拒绝。A6 只能在假执行者上验证请求的映射，验不了用户配置的覆盖。
- 本机模式的流量不经 Gatehouse：它走用户自己的订阅，模型流量不经 Gatehouse，不做脱敏，也不进组织审计，PRD 5 的"只有模型端点"抓包判定同样不覆盖它。ADR 0008 把它当作已知取舍；实现上宿主在归 `cloister` 的组织工作区里不拉起本机模式（3.4），所以组织任务不受影响，风险只留在个人任务和归其他插件的工作区。
- 本机模式的版本漂移：`codex`、`claude` 的版本由用户自己的安装决定，Alcove 不锁。ADR 0007 的托管模式有 `releases.json` 锁版本，本机模式没有；执行者协议或命令行参数变了（如 `--permission-prompt-tool`、stream-json），派发、监管与审批映射可能坏掉。边车登记前探测版本、不认识的版本不登记并说明原因，探测的范围待定。
- 计划编辑的多跳：面板 → 宿主 → `daily` 边车 → 引擎，再经 `ticket.changed` 回来，引擎可能不采纳或晚采纳；面板不能让用户以为改动已生效（3.4 待定第 3 条）。
- Windows 上的 worktree：路径长度（`<数据目录>\worktrees\<任务 id>` 加仓库内的深路径）、杀毒软件扫描新建的大量文件。基线机上实测。
