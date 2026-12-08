# 终端会话第 1 期验证（ADR 0014，2026-12-07）

分支 `feat/terminal-sessions`。本期覆盖 ADR 0014 验收 1–7、9–11，证据在 [2026-12-07-terminal-sessions/](2026-12-07-terminal-sessions/)。

## 怎么跑

- 假程序 e2e（验收 1–7、10，CI 的 Index e2e job 里也跑）：

  ```bash
  ALCOVE_TERMINAL_REPORT=$PWD/docs/validation/2026-12-07-terminal-sessions/fake \
    go test -tags e2e -run TestTerminalSessionsEndToEnd -count=1 ./internal/shell/
  ```

  假 `claude`、`codex` 是 `e2e/faketerm`，放在 PATH 上，由一个保留测试 PATH 的假登录 shell 拉起。它们按真实程序的位置写转录，执行 Alcove 给的 hooks（`--settings` / `-c hooks.*`），发 OSC 9，并把收到的输入、pid、参数记到 `fake/fake/`。
- 组织工作区（验收 9）：在 `e2e/executors_test.go` 的 `TestExecutors` 里加了五步，报告是 [org-executors.md](2026-12-07-terminal-sessions/org-executors.md)。要用 Index 跑，做法同主 e2e 套件。
- 真实命令（验收 11，不进 CI）：

  ```bash
  ALCOVE_TERMINAL_REAL=1 ALCOVE_TERMINAL_REPORT=$PWD/docs/validation/2026-12-07-terminal-sessions/real \
    go test -tags e2e -run TestTerminalSessionsReal -count=1 -timeout 30m ./internal/shell/
  ```

  会用本机登录 shell 找到的 `claude`、`codex` 和用户自己的账号。
  - Codex 用临时 `CODEX_HOME`：拷入 config.toml 和 auth.json，测试结束即删，所以信任 hooks 不会写进 `~/.codex`。
  - 临时工作区里放了项目级 `.claude/settings.json`（`defaultMode: default`）和 `.codex/config.toml`（`approval_policy = "on-request"`），确认卡才有东西可问。用户全局是 auto / YOLO 模式。
  - 测试会先清掉从宿主 Claude Code 会话继承的 `CLAUDECODE`、`CLAUDE_CODE_*` 等变量，模拟从 Dock 打开的 Alcove。

## 结果

- 假程序 e2e：见 [fake/report.md](2026-12-07-terminal-sessions/fake/report.md)，25 步全过。
- 组织工作区：TestExecutors 全过，其中终端会话五步都过。
- 真实命令（Claude Code 2.1.336、codex-cli 0.174.0）：见 [real/report.md](2026-12-07-terminal-sessions/real/report.md)，9 步全过。
  - 真实 Codex 的 `PermissionRequest` 出确认卡，点「允许」后命令执行，这也核实了 Codex 吃的 hook 输出格式。
  - Codex 新版的工具调用（JS 形式的 `tools.exec_command`）在步骤标题里显示为原始参数，见剩余风险。

## 真实命令走查改出来的问题

- **Claude Code 2.1 的转录被误判为读不懂。** 转录开头是 `mode`、`permission-mode`、`session-owner` 等新类型的行。原来的规则是「≥3 行、没有一行认识」，于是一开会话就切到了终端视图。现在只在「≥3 行、没有一行是带 `type` 的 JSON 对象」时才判为读不懂。
- **读不懂的转录不触发判断。** 读不懂的行不改变条目，原代码只在条目变化时才检查。现在条目没变也会检查（假程序 e2e 第 6 步发现的）。
- **Codex 0.174 启动时不跑本会话的 SessionStart hook。** 启动时到达的 SessionStart 和 UserPromptSubmit 来自 Codex 的后台记忆 agent：cwd 在 `memories_v2`，会话 id 也不同。现在的处理：
  - cwd 不是会话目录的 hook 一律不理；
  - Codex 的就绪改看屏幕：输入框底部出现「for shortcuts」，并且没有启动对话框（信任文件夹、审 hooks）挡着；
  - 会话 id 和转录路径取自本会话的第一个 hook。
  - 「Hooks need review」在输入框出现之后才弹出，这时发出的第一句会被它吞掉。所以输入框要连续 3 秒没有对话框挡着才算就绪。
  - 之后 Codex 再弹自己的对话框时，对话视图就提示「需要在终端里操作」并暂停发送。
- **TUI 自己的选择题和计划确认没有可靠的 Notification 信号。** 现在加了 PreToolUse/PostToolUse hook，只匹配 `AskUserQuestion|ExitPlanMode`：开始时出「需要在终端里操作」，答完收起。
- **继承宿主会话的环境变量会让 claude 不写转录。** Alcove 若是在 Claude Code 的终端里启动的，子进程会继承 `CLAUDECODE`、`CLAUDE_CODE_SIMPLE` 等变量，claude 就把自己当成子会话，既不写转录，也不跑 Alcove 的 hooks。从 Dock 打开时没有这些变量。见 PR 的剩余风险。
- **Codex 首次信任 hooks 要在终端里点「Trust all and continue」。** Codex 按 hook 命令记信任，而所有会话共用同一个 `<数据目录>/terminal/hook.cjs`，所以每台机器只需信任一次。启动宽限期（8 秒）一过，对话视图就提示到终端里完成。

## 代码审查（Codex Review）改出来的问题

PR #110 上的 6 条 P2 都已核实成立，都修了：

- **在终端里答的确认，结果判错。** 确认请求到达时，转录里可能已经有这次工具调用。它的结果会就地写进同一个条目，可原来只看确认之后新增的条目，于是一直悬着，退出时记成 `unknown`，或者算到后面同名的那次调用上。现在请求到达时记下转录里同名、还没完成的那次调用，用它自己的结果判定。
- **退出时会话记录可能没写完。** 退出前挂断时，回滚、manifest、conversation、decisions 是在不计数的 goroutine 里写的。现在都计入 `HangUpTerminals` 等待的同一组写盘。
- **程序没准备好就能发消息。** 从侧栏开的会话，PTY 一建好输入框就能用，消息可能落到登录或信任对话框里。现在 `sessionStarted` 之前输入框暂停，占位文字写「正在启动」，`terminalSend` 里也挡住。用户从终端切回对话视图，就当启动已经处理完。
- **Codex 转录可能认成同目录里另一个旧会话的。** 原来按文件修改时间找，同目录里还在写的旧会话也满足条件。现在改看 `session_meta.timestamp`，也就是会话的创建时间。
- **「终端会话」筛选结果为空时，筛选按钮跟着消失。** 筛选按钮不再随空状态一起隐藏，空时写「还没有终端会话」；这个筛选下也不再列插件任务。
- **中文文件名的改动打不开 diff。** 改用 `git status --porcelain=v1 -z` 并按 NUL 分隔解析（重命名、复制记录后面跟旧路径），路径不再带引号和转义。

第二轮复审又提了 4 条 P2，改动都小，也修了：

- **记录写盘不保序。** manifest 和 conversation 改用和任务转录相同的带版本号写盘（`saves.background`），先排的写不会盖掉后排的。
- **移除工作区时终端会话不挂断。** 移除成功后、丢掉视图前，先挂断这个工作区里还在跑的终端会话。
- **程序没装时第一句话丢了。** 程序找不到或预检不通过时，第一句话留回输入框，装好后可以直接发。
- **登录 shell 是 fish 时变量没去掉。** 去掉 `ALCOVE_*`、`*_API_KEY` 改用 `exec env -u …`，不再依赖 shell 自己的 `unset`。
