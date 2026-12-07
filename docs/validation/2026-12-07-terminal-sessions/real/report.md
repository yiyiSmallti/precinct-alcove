# 终端会话：真实 claude、codex（ADR 0014 验收 11）

2026-12-07T13:23:14-08:00 · 不进 CI，`ALCOVE_TERMINAL_REAL=1` 手动跑。版本：2.1.336 (Claude Code) · codex-cli 0.174.0 ·

| 验收 | 步骤 | 结果 | 证据 |
|---|---|---|---|
| 11·1 | Claude Code：从登录 shell 拉起，SessionStart hook 到达 | 通过 | [02-claude-started.png](02-claude-started.png) [claude-started.terminal.txt](claude-started.terminal.txt) |
| 11·1 | Claude Code：对话视图出用户消息和回复，状态回到「空闲」 | 通过 | [03-claude-reply.png](03-claude-reply.png) |
| 11·3 | Claude Code：PermissionRequest 出确认卡，点「允许」后命令执行 | 通过 | [04-claude-permission.png](04-claude-permission.png) [05-claude-allowed.png](05-claude-allowed.png) |
| 11·4 | Claude Code：对话、终端来回切三次，程序不重开 | 通过 | [07-claude-switched.png](07-claude-switched.png) |
| 11·5 | Claude Code：TUI 里的选择题让对话视图出「需要在终端里操作」 | 通过 | [08-claude-needs-terminal.png](08-claude-needs-terminal.png) [claude-needs-terminal.terminal.txt](claude-needs-terminal.terminal.txt) |
| 11·7 | Codex：从登录 shell 拉起，SessionStart hook 到达 | 通过 | [11-codex-started.png](11-codex-started.png) [codex-started.terminal.txt](codex-started.terminal.txt) |
| 11·7 | Codex：对话视图来自 rollout 转录，出用户消息和回复 | 通过 | [12-codex-reply.png](12-codex-reply.png) |
| 11·7 | Codex：PermissionRequest 出确认卡，点「允许」后到达 | 通过 | [13-codex-permission.png](13-codex-permission.png) [14-codex-allowed.png](14-codex-allowed.png) [codex-allowed.terminal.txt](codex-allowed.terminal.txt) |
| 11·7 | Codex：来回切三次，程序不重开 | 通过 | [16-codex-switched.png](16-codex-switched.png) |
