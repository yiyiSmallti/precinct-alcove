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
