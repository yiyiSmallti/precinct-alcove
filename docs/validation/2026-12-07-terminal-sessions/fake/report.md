# 终端会话 e2e（ADR 0014 验收 1–7、10）

darwin/arm64 · 2026-12-08T03:07:33Z · 假 `claude`、`codex`（e2e/faketerm）经假登录 shell 拉起。

| 验收 | 步骤 | 结果 | 证据 |
|---|---|---|---|
| 1 | 侧栏「+ › 新会话 › Claude Code」开会话，SessionStart hook 到达，默认对话视图 | 通过 | [01-sidebar-plus-menu.png](01-sidebar-plus-menu.png) [02-claude-opened.png](02-claude-opened.png) |
| 1 | 发消息后侧栏状态为「运行中」，对话里有「正在回复」 | 通过 | [03-claude-running.png](03-claude-running.png) |
| 1 | 对话视图依次为用户消息、命令一步和输出、README.md 的改动、回复；状态回到「空闲」 | 通过 | [04-claude-idle.png](04-claude-idle.png) [claude-turn1.entries.json](claude-turn1.entries.json) |
| 1 | 展开步骤，改动一步显示 diff（hello → hello from claude） | 通过 | [05-claude-edit-diff.png](05-claude-edit-diff.png) |
| 9 | 任务面板：这一行标「终端会话 · Claude Code」和状态「空闲」 | 通过 | [06-task-panel.png](06-task-panel.png) |
| 1 | 任务面板「终端会话」筛选；点这一行回到对话视图 | 通过 | [07-task-panel-filter.png](07-task-panel-filter.png) [08-claude-back-from-panel.png](08-claude-back-from-panel.png) |
| 2 | 输入框的文字以括号粘贴原样到达；运行中发的第二句排队，在下一轮到达 | 通过 | [09-claude-queued.png](09-claude-queued.png) [fake/claude.input](fake/claude.input) |
| 2 | 「停止」让假程序收到中断键（Esc），这一轮结束 | 通过 | [10-claude-stop-button.png](10-claude-stop-button.png) [11-claude-stopped.png](11-claude-stopped.png) |
| 3 | PermissionRequest 出确认卡，侧栏标「等你处理」 | 通过 | [12-claude-permission-card.png](12-claude-permission-card.png) |
| 3 | 点「允许」后假程序收到同意（hook 输出 behavior=allow） | 通过 | [13-claude-allowed.png](13-claude-allowed.png) [fake/claude.decisions](fake/claude.decisions) |
| 3 | 点「在终端里回答」后 hook 不给结论，视图切到终端，在终端里答 y | 通过 | [14-claude-answer-in-terminal.png](14-claude-answer-in-terminal.png) [fake/claude.decisions](fake/claude.decisions) |
| 3 | decisions.jsonl 两行：alcove/allow、terminal/allow（ADR 0013 answeredIn） | 通过 | [claude.decisions.jsonl](claude.decisions.jsonl) |
| 4 | 对话、终端来回切三次，pid 不变（31235）；终端里打的一句话在对话视图里 | 通过 | [15-claude-switch.png](15-claude-switch.png) [16-claude-typed-in-terminal.png](16-claude-typed-in-terminal.png) [17-claude-typed-shown.png](17-claude-typed-shown.png) [fake/claude.pid](fake/claude.pid) |
| 5 | Notification hook 和 OSC 9 后出「需要在终端里操作」，输入框暂停发送 | 通过 | [18-claude-needs-terminal.png](18-claude-needs-terminal.png) |
| 5 | 「去终端」处理后回到对话视图，提示消失 | 通过 | [19-claude-banner-cleared.png](19-claude-banner-cleared.png) |
| 5 | TUI 自己的选择题（AskUserQuestion 的 PreToolUse）出「需要在终端里操作」，在终端里答完（PostToolUse）提示消失 | 通过 | [20-claude-question-needs-terminal.png](20-claude-question-needs-terminal.png) [21-claude-question-answered.png](21-claude-question-answered.png) |
| 6 | 转录是不认识的格式：说明原因、换成终端视图、不再给切换，终端照常可用 | 通过 | [22-unreadable.png](22-unreadable.png) [23-unreadable-terminal.png](23-unreadable-terminal.png) |
| 7 | 新任务页的去处选「Codex（我的账号）」；Codex 启动时没有 SessionStart，看到输入框底部就算就绪，首句随会话发出；另一目录里的后台 agent 的 hook 不算这个会话的；对话来自 Codex 的转录和 hooks | 通过 | [24-new-task-picker-codex.png](24-new-task-picker-codex.png) [25-codex-turn1.png](25-codex-turn1.png) [codex-turn1.entries.json](codex-turn1.entries.json) |
| 7 | Codex 的 PermissionRequest 出确认卡，「允许」到达 | 通过 | [26-codex-permission-card.png](26-codex-permission-card.png) [27-codex-allowed.png](27-codex-allowed.png) |
| 7 | Codex 来回切三次，pid 不变 | 通过 | [28-codex-switched.png](28-codex-switched.png) |
| 10 | 退出确认后挂断：两个会话的程序都结束 | 通过 |  |
| 10 | 重启后任务面板里这个会话标「已退出」 | 通过 | [29-restart-task-panel.png](29-restart-task-panel.png) |
| 10 | 点开，对话视图显示完整历史（21 条） | 通过 | [30-restart-history.png](30-restart-history.png) [claude-after-restart.entries.json](claude-after-restart.entries.json) |
| 10 | 「继续」以 claude --resume <同一会话> 重开，接着对话 | 通过 | [31-restart-resumed.png](31-restart-resumed.png) [fake/claude.args](fake/claude.args) |
| 9 | manifest.json：仓库 sessionId 与任务 id 分开，带工作区和 agent 会话（ADR 0013） | 通过 | [claude.manifest.json](claude.manifest.json) |
