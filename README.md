# Alcove

Precinct 系列 · 每个人的 agent 工位（ADE）：拉起和监管本机 agent 的桌面客户端 + 插件宿主，内置 dsh（DeepSeek Harness）与 Index 两种运行时。

## 定位

Alcove 的定位按 [ADR 0008](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0008-three-tiers-and-alcove-as-ade.md)（草稿，2026-12-02）从「基于 dsh 的轻量桌面客户端」改为 ADE：每个人的 agent 工位。设计上它拉起和监管本机的 agent（dsh、Index 运行时、Pi、Codex、Claude Code），再加任务面板、审批收件箱、每个任务一个 git worktree 和 diff 查看。任务面板与 worktree 管理放在核心里，不做成插件；不装插件时它就是一个纯个人的 ADE，仍不依赖任何服务端。裸装没有 Index 这个调度角色（它在 `daily` 插件里），面板上只有用户自己开的任务，由用户直接选执行者。这些新增部分目前只是设计，没有实现，见下面「状态」里的「还没做」和 [SPEC 3.4](docs/SPEC.md)。

一个人自己的角落：常驻的 Go 进程（MyGo 原生 UI + 客户端核心）、按需拉起的完整 dsh 运行时、按需拉起的插件子进程。安装包为完整构建，运行时随包签名发布，与客户端同版本号。

**裸装只有 dsh 基础功能**：个人身份与 API 凭据（钥匙串，注入 dsh 进程）、工作区、对话与本机任务执行（dsh 完整能力：工具、审批、提问表单、子代理、skills、MCP）、运行时生命周期、每工作区 profile 的 dsh bundle 管理（dsh 原生机制，用户可装任意社区 bundle）、只有"从文件安装插件包"一个入口的插件宿主。没有日常 bot、记忆、日程、组织功能，也没有市场。不依赖任何服务端，模型调用直连 OpenAI 兼容端点；需要路由或脱敏时可指向单独运行的本机 [Gatehouse](https://github.com/yiyiSmallti/precinct-gatehouse)。

其余一切都是 Alcove 插件，由 [Dovetail](https://github.com/yiyiSmallti/precinct-dovetail) 提供（只上第一方插件）：

- `dovetail`：插件市场本身。随安装包预装、可卸载；没有它宿主仍能从文件安装。

- `daily`：本机日常 bot（对话视图、记忆、日程提醒、信箱）。装上它就是个人版。目前随安装包预装、可卸载。
- `cloister`：组织功能（加入组织、工作区归属、同步与租约、主力环境切换、云端任务），依赖 `daily`。装上它就是组织版。目前随安装包预装、可卸载；没加入组织时只是闲着。

在整个系列里分三层（ADR 0008）：第 1 层是 Cloister 服务端的总 bot，只提议、整理、提醒，不派单也不执行；第 2 层是成员的 bot，以 Index 的身份出现，由 `daily` 插件承载，默认跑在成员本机，接任务、规划、选执行者、监管、汇总、回报，自己不干重活；第 3 层是执行者，即本机的 dsh、Index 运行时、Pi、Codex、Claude Code，以及 Cloister 的云沙盒，在分到的 worktree 或工作区里干活。云沙盒由 Index 经 Cloister 编排器派发，不经过 Alcove 的运行时。层间只走现有的固定通道，Alcove 承载第 2、3 层在本机的部分。

## 插件机制

- 插件包就是标准 dsh 插件 npm 包（`.tgz` + Ed25519 签名），遵循 dsh 官方插件协议：`engines.dsh` 版本范围、组合包 patch，经 `dsh plugin add` 安装（[ADR 0001](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0001-plugin-packages-are-dsh-packages.md)）。
- 宿主侧能力在 `package.json` 的 `alcove` 字段声明：Alcove 版本范围、能力（设置页、工作区钩子、运行时启动钩子、provider 端点、后台、信箱、深链，以及设计中的任务来源 `task_source`）、目标 profile、声明式 UI、可选边车可执行文件。
- 边车是子进程，JSON-RPC over stdio；宿主握手校验协议版本，按声明的能力授权。
- UI 为声明式贡献（设置页、侧栏项、卡片模板），由 Alcove 用 MyGo 渲染，插件不画像素。
- 边车的参考模式：hashicorp/go-plugin（子进程 + RPC、握手、版本协商），改用 JSON-RPC over stdio 与 dsh 运行时一致。

两层插件：Alcove 插件（子进程，第一方）管宿主侧能力；dsh bundle（Node 内，开放生态）管运行时内能力。profile 在每次拉起 dsh 时按工作区归属组装，组织工作区只载入策略白名单内的 bundle。

Alcove 核心不含任何 Cloister 代码，也不含日常 bot。

## 与系列其它项目的关系

只通过插件和线协议关联，不共享代码库。总览与架构文档见 [Charter](https://github.com/yiyiSmallti/precinct-charter)。

## 文档

- [首期 PRD](docs/PRD.md)
- [首期执行 Spec](docs/SPEC.md)

## 状态

首期开发中。平台为 Windows 10+ x64 与 macOS 13+（[ADR 0002](https://github.com/yiyiSmallti/precinct-charter/blob/main/docs/adr/0002-macos-joins-the-mvp.md)）。

已有：对话与运行时、插件宿主与边车、市场与预装（`dovetail`、`daily`、`cloister`）、组织工作区、诊断包。验收是 `e2e/` 下的 Go 测试（`go test -tags e2e ./e2e/`，要 `ALCOVE_E2E_NODE` 与 `ALCOVE_E2E_DSH`），报告写到 `e2e/report/`，这个目录不入库。CI 在 Linux 上跑同一条命令，但日常 bot 几套要 `DOVETAIL_DAILY_TGZ`（打好的 `@precinct/daily`）、市场一套要 precinct-dovetail 的检出，CI 里没有，所以这几套在 CI 里是跳过的，只在本机跑过。0.1.0 的 macOS 与 Windows 安装包在基线机上验过，见 [安装包验证](docs/validation/2026-11-02-packages.md)。

个人版整链验收是 `e2e/personal.sh`（Charter 架构文档第 7 节第 8 条的个人那条）：同一个核心、同一份数据目录里，配置 API → 与日常 bot 对话并设提醒 → 打开个人工作区完成一个要审批的任务 → 两个运行时空闲退出 → 提醒到点由边车弹出。在 Linux 上它把被测进程放进单独的网络命名空间并抓下发出的全部流量，由测试判定是否只有模型端点；别的系统上只跑链路，报告里那一步记为 SKIP。它要 precinct-dovetail 的检出来打 `daily` 包，CI 里是单独的 `personal` 工作流。它不从安装包装起（那是 A5），模型是假的。

组织版整链验收的第一段是 `e2e/org.sh`（同一条的组织那条）：真实的 daily 与 cloister 两个插件、真实的 Cloister 和 Gatehouse 接在一个 Alcove 核心上，走完扫码加入 → 管理员批准设备 → 文件夹设为组织工作区 → 回合经网关出去，手机号和客户名在到外部模型的请求里是占位符、回到对话里是原值 → 组织的审计里只有类别与计数 → 另一台设备把工作区接走后本机只读（模型写不进文件，要求提权也不问用户、直接不给），写入权回来后又能写 → 退出组织后文件夹从本机删掉、旧的网关令牌失效。模型提供方、企业微信、云沙盒编排是假的。它要 precinct-dovetail、precinct-cloister、precinct-gatehouse 三个检出和一个 Postgres。后面几段还没做：在企微里与 bot 对话和提醒、派云端任务、主力环境切换。

还没做：

- Developer ID 公证与 Windows 代码签名（没有证书；`installer/build.sh` 的 `ALCOVE_SIGN` 可以用自己的证书签名）。
- 自动更新：代码已在，首期安装包不配更新源（PRD 0.3）。
- 安装包瘦身之后的 Windows 安装包还没有重新打和验。
- Windows 上的托盘、中文输入法、讲述人、远程桌面未测。
- ADE 方向（ADR 0008，设计在 [SPEC 3.1、3.2、3.4](docs/SPEC.md)，以下都没有实现）：
  - 任务面板与审批收件箱：三个来源（宿主内置的用户自己开的任务、`daily` 推来的 Ticket 与子任务、`cloister` 的看板与确认卡，确认用任务上的 `actions` 按钮表达）、计划可见可改（以 Index 的引擎为准）、各执行者的审批汇总。
  - 每个任务一个 git worktree，运行时进程的键从 `(profile, cwd, Kind)` 改为 `(profile, worktree, Kind)`；面板里看 diff。
  - 宿主能力 `task_source`（`tasks.upsert`、`tasks.remove`，宿主回调 `onTaskEdit`），以及 `task.launch` 对应的宿主 `task.start` 新加的 `executor`、`worktree`（名字，由宿主建）。
  - 本机模式：边车在 PATH 上找到 `codex`、`claude`，登记成与托管模式分开的 `kind`（如 `codex-native`），`runtime.register` 加 `mode: managed | native`；沿用用户自己的家目录与登录，不注入 SOUL、「关于我」、全局技能、凭据和拉起钩子给的变量。
  - 新执行者 `claude-code`（托管与本机两种模式）。
  - 组织任务不设执行者白名单：组织工作区可以用任何已登记的执行者，包括本机模式，不再固定 dsh；`executors.local.enabled` 仍是总开关。宿主仍约束网关路由、只读和 `PRECINCT_ORG_BLOCKED`，本机模式的流量不经 Gatehouse。
  - 项目 Issue 开工须本人确认：计划做完后停在「待确认」，面板上提供「开工」「改计划」「退回」，点了「开工」才拉起执行者，不能在设置里关掉。

许可：MIT。
