# Alcove 首期 PRD

版本 0.2 · 对应架构文档 v0.18 · 范围：首期（MVP）

0.2 变更（2026-11-01，liuliu）：macOS 纳入首期，与 Windows 同等验收。

0.3 变更（2026-11-02，liuliu）：首期不开自动更新，发布位置以后再定。首期安装包不配更新源，应用内更新代码已在（设置页"更新"），配置 `updates` 后即生效；A5 改为安装包验收，增量更新验收顺延。

0.4 变更（2026-12-02，草稿）：按 [ADR 0008](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0008-three-tiers-and-alcove-as-ade.md)，Alcove 的定位改为 ADE（每个人的 agent 工位）。目标、用户、范围、功能需求（F8–F14）、验收（A6、A7）补了 ADE 增量，全部是设计，未实现，排期见 SPEC 4 的 M6。ADR 没有说这些是否算首期，这里单列为"ADE 增量"，不改变首期的两条衡量标准。

## 1. 目标

交付一个裸的 dsh 桌面客户端：安装即用、零服务端、完整 dsh 能力，并提供插件宿主，使日常 bot 与组织功能可以在不重编译的前提下由插件加上。首期衡量标准只有两条：低配 Windows 机器与 Mac 上都可用，裸装不含任何业务功能。

ADE 增量（ADR 0008，0.1.7 已实现）：Alcove 是每个人的 agent 工位。在裸装之上，让一个人能同时派发、监管本机的多个 agent：每个任务一个 git worktree，可以并行；所有执行者的审批汇到一个收件箱；任务和 Index 的计划集中在一个面板里，结果能直接看 diff。不装插件时它就是纯个人的 ADE，仍然不依赖任何服务端；裸装没有 Index 这个调度角色（它在 `daily` 插件里），面板上只有用户自己开的任务，由用户直接选执行者。

## 2. 用户与场景

- 个人用户：有自己的模型 API，想在本机用 dsh 做工作任务，不想碰命令行。
- 组织成员（装 `cloister` 插件后）：同一个客户端，加入组织后多出组织工作区与云端能力。首期 Alcove 自身只保证插件宿主能力到位，组织功能的体验由 Dovetail 的插件负责。
- 终端管理员：需要一个签名安装包（Windows）或签名并公证的应用（macOS）、可控的更新源、可禁用本地执行的策略开关。

ADE 增量（ADR 0008，0.1.7 已实现）：

- 个人 ADE 用户：本机已有 Codex、Claude Code 和自己的订阅，想在一处派发多个任务、让它们在各自的 worktree 里并行干，统一审批、统一看 diff，不碰命令行。裸装就可以用，不依赖服务端；只装 `daily` 后多出 Index，由她规划、拆成并行的子任务并选执行者。
- 组织成员（装 `cloister` 后）：项目 Issue 经 `cloister` 和 `daily` 到本机的 Index，她规划、选执行者；计划做完后任务停在「待确认」，成员在面板上看计划，点「开工」才拉起执行者，也可以改计划或退回；任务、子任务和各自的执行者都在同一个任务面板里，成员能看计划、改计划（换执行者、取消子任务、调顺序）；`cloister` 的看板页和确认卡也在面板里。
- 终端管理员：组织任务可以用内置运行时和任何已登记的托管模式执行者，不能用本机模式。本机模式走用户自己的订阅，模型流量不经 Gatehouse，不做脱敏，组织的审计里也没有，组织管不住它，所以宿主在组织工作区里不拉起本机模式的执行者，执行者选择里把它置灰并写明原因。`executors.local.enabled` 仍是总开关，关掉后本机不能执行任何任务。宿主的其余约束：内置运行时和托管执行者走拉起钩子给的组织网关路由，模型流量经过 Gatehouse；工作区只读期间以只读方式拉起；`PRECINCT_ORG_BLOCKED` 时拒绝启动；不碰个人凭据。个人任务不受组织策略约束。

## 3. 范围

首期内：

1. 安装与更新：Windows x64 签名安装包；macOS 通用二进制（Apple Silicon 与 Intel）的 `.app`，Developer ID 签名并经 Apple 公证，以 `.dmg` 分发。两者都是完整构建（含对应平台的 Node 与 dsh-base）。签名增量更新与可配置的更新源已实现，首期发布不启用（0.3）。
2. 个人身份：首次启动生成本地身份；API 凭据录入与管理（provider、base_url、key），key 存系统凭据库（Windows 凭据管理器、macOS 登录钥匙串），仅在拉起 dsh 时注入进程。
3. 工作区：新建、打开、重命名、移除（不删文件）；每个工作区一个目录；首期全部个人归属。
4. 对话与任务：通用 dsh 事件视图：消息、工具调用摘要与展开、审批卡（允许/拒绝/总是允许）、提问表单、子代理进度、会话列表与续跑、按会话选模型与思考强度；非流式整条消息。
5. 运行时生命周期：按需拉起、空闲退出（默认 10 分钟，可钉住）、运行中列表、手动停止；一个工作区一个进程（ADE 增量下，git 仓库里的任务改为一个 worktree 一个进程，见下面的 ADE 增量与 SPEC 3.1）。
6. profile 与 dsh bundle 管理：每工作区 profile；从 npm registry 或本地 .tgz 添加 bundle；`--dump-config` 校验；错误可读。
7. 插件宿主：从文件安装插件包（插件包即标准 dsh 插件 npm 包，经 `dsh plugin add` 安装，见 Charter ADR 0001）；签名、`engines.dsh` 与 `alcove` 字段校验；边车子进程 JSON-RPC；能力授权并在安装时展示；声明式 UI 渲染（设置页、侧栏项、卡片模板）；崩溃重启限频；卸载。
8. 诊断：一键导出脱敏日志包。
9. 策略开关（供 `cloister` 插件写入，Alcove 读取）：`executors.local.enabled`、更新源、插件白名单与强制列表、签名要求。

首期外：日常 bot、记忆、日程（`daily` 插件）；组织功能（`cloister` 插件）；市场视图（`dovetail` 插件）；Linux；多语言 UI；自绘插件视图。

ADE 增量（ADR 0008，0.1.7 已实现，单列；设计见 SPEC 3.1、3.2、3.4，各块完成情况与余项见 SPEC 4 的 M6）：

- E1 任务面板：集中显示三个来源的任务：宿主内置的"用户自己开的任务"、`daily` 推来的 Ticket 与子任务（含各自的执行者）、`cloister` 的看板页与确认卡（确认卡和子 Issue 提议的确认都用任务上的 `actions` 按钮表达）。计划以 Index 的引擎为准，面板显示并可改（换执行者、取消子任务、调顺序），改动经插件转给引擎生效，面板不自存。
- E2 审批收件箱：汇总所有执行者（含本机模式）的审批与提问，每个决定仍记入 `decisions.jsonl`。
- E3 每个任务一个 git worktree：在 git 仓库里的任务默认新建 worktree，同一执行者可以并行跑多个任务，运行时进程按任务管理；不是 git 仓库或本机没有 `git` 时不建 worktree，同一工作区的任务按顺序执行。任务汇总后可在面板里查看 diff。
- E4 本机模式：边车在 PATH 上找到 `codex`、`claude`，登记成与托管模式分开的 `kind`；沿用用户自己的家目录、登录或订阅、MCP 和 skills，不注入 SOUL、「关于我」、全局技能、Alcove 凭据和拉起钩子给的变量；ADR 0007 的托管模式保留。
- E5 任务来源插件：宿主能力 `task_source`（`tasks.upsert`、`tasks.remove`，宿主回调 `onTaskEdit`），`tasks.upsert` 带 `actions`，`task.launch` 对应的宿主 `task.start` 增加 `executor`、`worktree`（名字，由宿主建），由宿主按白名单复核。
- E6 新执行者 `claude-code`（托管与本机两种模式），沿用 `runtime_provider`。云沙盒不经 Alcove 的运行时，由 Index 经 Cloister 编排器派发。
- E7 组织任务不固定 dsh：组织工作区可以用内置运行时和任何已登记的托管模式执行者，本机模式除外（模型调用不经组织网关，见 F12）；`executors.local.enabled` 仍是总开关。宿主仍尽量约束网关路由、只读、`PRECINCT_ORG_BLOCKED` 与个人凭据；`task.start` 收到 `executor` 时核对执行者是否已登记、是不是本机模式、能否满足只读要求。
- E8 项目 Issue 开工须本人确认：Index 做完计划后任务停在「待确认」，面板显示计划并提供「开工」「改计划」「退回」，本人点「开工」后才拉起执行者；这一关不能在设置里关掉。

## 4. 功能需求

- F1 Windows 安装包双击安装，无管理员权限也能装到用户目录；macOS 从 `.dmg` 拖入「应用程序」或 `~/Applications` 即可，无需管理员，首次打开 Gatekeeper 不报警。首次启动 ≤ 2 s 到可交互（基线机）。
- F2 凭据不落盘明文；导出日志包不含 key；dsh 进程退出后 key 不残留在任何文件。
- F3 对话视图对 dsh 的审批与提问事件做到"不丢、不重复、可追溯"，每个审批决定有本地记录。
- F4 运行时异常退出时，会话 JSONL 不损坏，重开工作区可续跑。
- F5 插件安装流程：选择文件 → 校验签名、`engines.dsh` 与 `alcove.host` 版本范围 → 展示能力清单 → 用户确认 → 经 `dsh plugin add` 装入包仓与 `alcove.profiles` 列出的 profile → `--dump-config` 校验。任一步失败回滚。同一个包不经 Alcove、直接用 `dsh plugin add` 也能装进任意 dsh profile（只缺宿主侧能力）。
- F6 插件崩溃 3 次/分钟自动停用并提示。
- F7 `executors.local.enabled=false` 时，拉起运行时的所有入口不可用并说明原因，运行时文件保留。

ADE 增量（ADR 0008，0.1.7 已实现）：

- F8 任务面板有三个来源：宿主内置的用户自己开的任务、`daily` 推来的 Ticket 与子任务、`cloister` 的看板页与确认卡（`task_source` 插件按 `origin` 分组，用 `parentId` 表示子任务）。一个任务显示来源、状态、执行者与模式（托管或本机）、所在 worktree。计划以引擎为准：面板显示，用户可以改（换执行者、取消子任务、调顺序），改动经 `onTaskEdit` 交给来源插件、再由引擎采纳，面板不自存计划。任务上的 `actions` 按钮被点击时，同样经 `onTaskEdit{id, change:{action}}` 发给推这条任务的来源插件。用户自己开的任务由用户直接选执行者。
- F9 每个任务一个 git worktree：在 git 仓库里的任务默认新建，同一工作区、同一执行者可以同时跑多个任务，互不覆盖文件；运行时进程按任务管理，空闲退出、钉住、停止各算各的。不是 git 仓库或本机没有 `git` 时不建 worktree，同一工作区的任务按顺序执行。运行时的可写范围除了 worktree，还要包括 git 公共目录里提交要写的部分（`objects/`、`refs/`、`logs/` 和 `worktrees/<名字>/`），否则执行者在 worktree 里提交会被当成越界写入。
- F10 审批收件箱汇总所有执行者的审批与提问，每条标明任务、执行者与模式。每个决定仍追加到 `decisions.jsonl`（F3 的要求对所有执行者、两种模式都成立）。内置运行时与托管模式回连失败一律不放行（ADR 0007 决定 6）。本机模式下 Claude Code 的权限请求交给 Alcove 宿主提供的 MCP 工具，这个工具连不上时一律拒绝；其余 Alcove 给执行者能给的最严参数，但用户自己的配置可能放得更宽，Alcove 只能保证收到的请求都进收件箱。
- F11 本机模式：边车在 PATH 上找到 `codex`、`claude` 并解析成绝对路径后登记，`kind` 与托管模式分开，两者可以同时登记；沿用用户自己的家目录、登录或订阅、MCP 和 skills；Alcove 只负责派发、监管、审批映射和 diff；拉起时只给工作目录和任务说明，不注入 SOUL、「关于我」、全局技能、凭据和拉起钩子给的变量。命令找不到时边车不登记，在插件设置页说明原因，不静默降级成托管模式。`executors.local.enabled=false` 对两种模式同样生效（F7）。
- F12 组织任务（工作区归 `cloister` 插件的任务）可以用内置运行时和任何已登记的托管模式执行者，不能用本机模式。为什么：本机模式的执行者用用户自己的订阅，模型流量不经过 Gatehouse，不做脱敏，也不进组织审计，组织管不住，所以宿主在组织工作区里拒绝拉起它，报错里只列本机实际可用的执行者；执行者选择里本机模式置灰，写明「组织工作区的模型调用要经过组织网关，本机模式不支持」。`executors.local.enabled` 仍是总开关，关掉后任何执行者都不拉起（F7）。宿主的其余约束：内置运行时和托管执行者由拉起钩子给组织网关路由，模型流量经过 Gatehouse；工作区只读期间以只读方式拉起；`PRECINCT_ORG_BLOCKED` 时拒绝启动；不碰个人凭据；做不到只读的执行者，只读期间不在组织工作区里拉起，执行者选择里也提前置灰并写明原因。`task.launch` 对应的 `task.start` 带 `executor`、`worktree` 时，宿主核对三件事：执行者是否已登记，是不是本机模式，能否满足当前工作区的只读要求；做不到回 `accepted: false` 并带原因，Index 换一个或请人决定。
- F13 汇总后能在面板里看任务所在 worktree 的 diff，基线是任务创建时工作区的 `HEAD`。
- F14 项目 Issue 开工须本人确认（ADR 0008 决定 3）：项目 Issue 的 Ticket 在 Index 做完计划后停在「待确认」，面板上显示计划，并提供「开工」「改计划」「退回」三个按钮（任务上的 `actions`，点击经 `onTaskEdit{id, change:{action}}` 发给推这条任务的边车）。本人点了「开工」之后才拉起 Worker；在此之前引擎不派 Worker，所以没有执行者被拉起。这一关对每个项目 Issue 都有，不能在设置里关掉。主力在云端时，确认在客户端或企微的卡片上做，不在 Alcove 面板里。

## 5. 非功能需求

- 基线机：Windows（4 核 8 GB 集成显卡 Win10）与 Mac（Apple Silicon 8 GB，macOS 13+，先以用户的 Mac mini 为准；Intel Mac 跑通 A1 即可）。Alcove 空闲内存 ≤ 60 MB（口径为进程自身占用：macOS 的 physical footprint，即活动监视器“内存”列；Windows 的专用工作集，即任务管理器“内存”列。不用 RSS，因为它主要是各应用共用的系统库；不含打开工作区后的 dsh 运行时）；dsh 冷启动 ≤ 3 s；安装包 ≤ 400 MB（macOS 通用包另计，≤ 500 MB）。数字以验证周结论为准。
- 中文输入法（Windows 微软拼音、macOS 系统拼音）无阻断缺陷；Windows VDI 下可用（原生或 webview 回退）。
- 无任何对外网络请求，除用户配置的模型端点与更新源。ADE 增量的本机模式是例外：`codex`、`claude` 由执行者自己联网，走用户自己的订阅，Alcove 管不到这些流量，所以 A1 与 `e2e/personal.sh` 的"只有模型端点"抓包判定只对托管模式和内置运行时成立。
- 签名：安装包、更新包、插件包三类签名链独立可轮换。
- ADE 增量：每个任务一个运行时进程，并行任务数受基线机内存限制。空闲内存口径不变（不含运行时），并行上限与任务进程的内存占用要在 M6 的验证里测出来再写进这里。

## 6. 依赖与接口

- dsh：`@deepseek-ai/dsh` 锁版本，`dsh-sdk-app` JSON-RPC；`sdk-minimal` 沙盒为 `danger-full-access`，Alcove 不另做隔离，文档如实说明。
- MyGo：原生模式为主（Windows 与 macOS 均 GPU 绘制，macOS 走 Metal），页面级 webview 回退（WebView2 / WKWebView）。
- macOS 分发依赖 Apple Developer ID 证书与公证账号（终端用户无感，发版流水线需要）。
- 对插件：包格式遵循 dsh 官方插件协议；宿主侧能力走 Alcove 宿主扩展协议 v1（见 SPEC 3.2）。
- 对模型：OpenAI 兼容端点；可指向本机 Gatehouse。
- ADE 增量：worktree 与 diff 依赖本机的 `git`，没有 `git` 时不建 worktree，同一工作区的任务按顺序执行；本机模式依赖用户自己装在 PATH 上的 `codex`、`claude`，Alcove 不随包带它们，也不管它们的版本与登录。

## 7. 验收标准（端到端）

脚本化、可重复，产出 `e2e/report/*.md` 与截图。A1–A5 在 Windows 基线机与 Mac 基线机上各跑一遍，报告分平台：

- A1 干净的基线机安装 → 配置一个 API → 新建工作区 → 发起一个含文件写入与审批的任务 → 审批 → 完成 → 10 分钟后运行时自动退出；全程抓包只有模型端点流量。
- A2 添加一个社区 dsh bundle（.tgz）到个人工作区 → `--dump-config` 通过 → 下次拉起可见其命令。
- A3 安装一个测试插件包（空组合包 patch + Go 边车，Windows 与 macOS 各一份，带设置页声明）→ 包出现在目标 profile 的 `dsh.profile.bundles` 且 `--dump-config` 通过 → 设置页可见 → 让边车崩溃 3 次 → 自动停用 → 卸载后各 profile 与包仓都无残留；另把 `engines.dsh` 改成不兼容范围重打包 → 安装被拒。
- A4 导出诊断包 → 用脚本扫描确认不含 key 字样与凭据。
- A5 安装包：从安装包（Windows 安装程序 / macOS `.dmg`）装到干净的基线机 → 启动 → 随包运行时（node、dsh、pnpm）可用 → `alcove://` 链接交给已开的实例 → 卸载后不留程序文件（数据目录保留）。增量更新（N 版升到 N+1 版，运行时同步变化，工作区与设置保留）顺延到开启自动更新时。

ADE 增量的验收（ADR 0008；A6 在 macOS 上通过，A7 由 `e2e/executors_test.go` 覆盖，Windows 基线机未跑；是 ADR 0008 验收第 1、3 条的 Alcove 侧，报告同样写到 `e2e/report/`，排在 M6）：

- A6 单人 ADE（ADR 0008 验收 1 的 Alcove 侧）：只装 `daily`（要 precinct-dovetail 的检出来打包，同 `e2e/personal.sh`），模型是假的，按脚本让 Index 把一个个人请求拆成两个并行的子 Ticket，分别交给本机模式的 Codex 与 Claude Code（测试用假的 `codex`、`claude` 放在 PATH 上，由边车登记成各自的本机模式 `kind`）→ 宿主为每个子任务建一个 git worktree，两个进程并行跑，进程键里的 worktree 各不相同 → 面板上看得到计划（父子任务与各自的执行者）→ 两个执行者各有一次越界写入，审批收件箱里各出现一张卡，决定追加到 `decisions.jsonl`，拒绝的写入没有发生 → 在面板里把一个子任务改派给另一个执行者：`onTaskEdit` 到达 `daily` 边车，引擎采纳并重新 `task.launch` 后，宿主按新的执行者拉起（引擎一侧的行为在 Dovetail 的仓库里验）→ 汇总后在面板里能看到两个 worktree 各自的 diff → Alcove 进程自身没有对外连接（抓包做法同 `e2e/personal.sh`：Linux 上判定，其他系统记 SKIP）。另有一个非 git 目录里的两个任务，核对没有建 worktree、按顺序执行。裸装（不装 `daily`）时面板上只有用户自己开的任务，也核对一遍。
- A7 组织任务的执行者（ADR 0008 验收 3 的 Alcove 侧）：组织工作区（归 `cloister`）里的任务，`task.launch` 选托管模式的执行者照常拉起，走组织网关路由；选本机模式的 Claude Code（测试里用假的 `claude`），`task.start` 回 `accepted: false`，原因说明本机模式不经组织网关、并列出本机可用的执行者，直接拉起也被拒绝；工作区只读期间（例如被另一台设备接走）以只读方式拉起，写入被拒；`executor` 指向没登记的执行者，或只读期间指向做不到只读的执行者，`task.start` 回 `accepted: false` 并带原因；`executors.local.enabled=false` 时任何执行者（内置、托管、本机）都不拉起（F7）。
- A6、A7 与 A1–A5 一样在两台基线机上各跑一遍。
