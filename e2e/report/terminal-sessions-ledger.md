# 终端会话进组织会话台账 e2e（ADR 0013 S5，ADR 0014 第 1、2 期）

darwin/arm64 · 2026-12-09T07:53:01Z · 组织工作区归假插件（e2e/fakeplugin，声明 `session_export`）所有：插件经自己的 JSON-RPC 连接收 `onSessionChanged`，用 `sessions.read`（带组织脱敏密钥）读回。假 `claude`（e2e/faketerm）在终端里跑；假本机执行者（e2e/fakeruntime，kind claude-code-native）每轮跑 `claude -p --resume <id>`。

截图、`sessions.read` 原样返回的 JSON、假程序日志在本机 `e2e/report/terminal-sessions-ledger/`（不进版本库），按下面的命令可复现。

复现：`ALCOVE_TERMINAL_LEDGER_REPORT=$PWD/e2e/report/terminal-sessions-ledger go test -p 2 -tags e2e ./internal/shell -run TestTerminalSessionsLedgerEndToEnd -count=1`（PATH 上要有 node）

| 步骤 | 结果 | 说明 |
|---|---|---|
| 1. 组织工作区开 Claude Code 终端会话跑两轮 | 通过 | 每轮结束插件收到 `onSessionChanged(turn)`；`sessions.read` 读回 message、tool（Bash）事件，seq 从 1 连续；清单 `kind=terminal`、`runtime=claude`、`agentSessions=[claude 会话 id]`。`01-terminal-turns.json` |
| 2. 权限确认在 Alcove 里点「允许」 | 通过 | hook 放行（`fake/claude.decisions` 里 `hook=allow`），插件收到 `onSessionChanged(approval)` |
| 3. 「转成任务」，任务跑一轮 | 通过 | 写进同一个仓库 sessionId，seq 接着往下编；清单 `tasks=[term-…, chat-…]`、`kind=task`、`kinds=[terminal, task]`。`03-converted.json` |
| 4. 任务上「在终端里打开」，终端里答「拒绝」 | 通过 | 卡片上点「在终端里回答」后在终端里答 n；结果从转录（tool_result 是拒绝）推断为 deny，decisions.jsonl 第二行 `terminal/deny` |
| 5. 再「转成任务」回到任务跑一轮，读回整段对话 | 通过 | seq 1…15 连续，每条消息恰好一次：终端重开时转录里重放的任务那一轮、终端前一段，以及任务回来后执行者视图里的旧条目都没有再导出。`05-conversation.json` |
| 5. 两条 approval 都在这个会话里 | 通过 | seq 6：`answeredIn=alcove`、`outcome=allow`（转换前）；seq 12：`answeredIn=terminal`、`outcome=deny`（转回终端后），都带 `device` |
| 5. 始终一个会话 | 通过 | `sessions.list` 只有这一条；清单 `tasks=[终端, 任务]`、`agentSessions=[claude 会话 id]`、`kind=task`（当前）、`kinds=[terminal, task]` |
| 6. 普通 shell | 通过 | 开始就有清单（`kind=shell`）；挂断后只有一条 `artifact/diff`（列出它新建的 `shell-made.txt`），没有对话条目，滚屏里的 `echo SCROLLBACK-MARK` 不在事件里；状态 done，插件收到 `end`。`06-shell.json` |
| 7. 转录读不懂的 Claude Code 终端会话 | 通过 | 结束时只有清单和一条 `artifact/diff`（README.md 被改），没有对话条目，发出的话不在台账里；插件收到 `end`。`07-unreadable.json` |
