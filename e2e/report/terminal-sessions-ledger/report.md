# 终端会话进组织会话台账 e2e（ADR 0013 S5，ADR 0014）

darwin/arm64 · 2026-12-09T15:42:29Z · 组织工作区归假插件（e2e/fakeplugin，声明 session_export）所有，插件经自己的 JSON-RPC 连接收 onSessionChanged、用 sessions.read（带脱敏密钥）读回；假 `claude`（e2e/faketerm）在终端里跑，假本机执行者（e2e/fakeruntime，claude-code-native）每轮跑 `claude -p --resume <id>`。复现：`ALCOVE_TERMINAL_LEDGER_REPORT=$PWD/e2e/report/terminal-sessions-ledger go test -p 2 -tags e2e ./internal/shell -run TestTerminalSessionsLedgerEndToEnd -count=1`

| 验收 | 步骤 | 结果 | 证据 |
|---|---|---|---|
| 1 | 组织工作区开 Claude Code 终端会话跑两轮：每轮结束插件收到 onSessionChanged(turn)；sessions.read 读回 message、tool 事件，seq 从 1 连续，清单 kind=terminal、agentSessions 是 claude 的会话 id | 通过 | [01-claude-turns.png](01-claude-turns.png) [01-terminal-turns.json](01-terminal-turns.json) |
| 2 | 终端会话的权限确认在 Alcove 里点「允许」：hook 放行，插件收到 onSessionChanged(approval) | 通过 | [02-permission-card.png](02-permission-card.png) [03-allowed.png](03-allowed.png) [fake/claude.decisions](fake/claude.decisions) |
| 3 | 「转成任务」后任务跑一轮：写进同一个仓库 sessionId，seq 接着往下编；清单 tasks 两边的 id，kind=task、kinds=[terminal, task] | 通过 | [04-task-turn.png](04-task-turn.png) [03-converted.json](03-converted.json) |
| 4 | 任务上「在终端里打开」，终端里再要一次权限，卡片上点「在终端里回答」后在终端里答 n：结果从转录推断为 deny | 通过 | [05-answer-in-terminal.png](05-answer-in-terminal.png) [06-denied-in-terminal.png](06-denied-in-terminal.png) [fake/claude.decisions](fake/claude.decisions) |
| 5 / 不重复 | 再「转成任务」回到任务跑一轮：整段对话读回来每条消息恰好一次（终端重开时转录里重放的任务那一轮、终端前一段，以及任务回来后它的旧条目，都不再导出），seq 1…15 连续 | 通过 | [07-back-to-task.png](07-back-to-task.png) [05-conversation.json](05-conversation.json) |
| 2 / 4 | 两条 approval 事件都在这个会话里：转换前 Alcove 里点的 answeredIn=alcove、outcome=allow（seq 6），转回终端后终端里答的 answeredIn=terminal、outcome=deny（seq 12） | 通过 | [05-conversation.json](05-conversation.json) |
| 5 / 一个会话 | 终端 → 任务 → 终端 → 任务始终一个仓库 sessionId（sessions.list 只有一条）；清单 tasks=[终端, 任务]、agentSessions=[claude 会话 id]、kind=task（当前）、kinds=[terminal, task] | 通过 | [05-conversation.json](05-conversation.json) |
| 6 | 普通 shell（runtime shell）：开始就有清单（kind=shell）；命令报 OSC 7501 working 时台账 running，报 idle 后回到 idle；结束时只有一条 diff 制品（列出它新建的 shell-made.txt，以及挂断时它在 HUP 处理里 1 秒后才写的 shell-late.txt；挂断后立刻「继续」也等这份 diff 写完才起新一轮，新一轮换新的仓库 sessionId），没有对话条目，滚屏里的 SCROLLBACK-MARK 不出现在事件里；插件收到 end | 通过 | [08-plain-shell.png](08-plain-shell.png) [06-shell.json](06-shell.json) |
| 7 | 转录读不懂的 Claude Code 终端会话：结束时只有清单和一条 diff 制品（README.md 被改），没有对话条目；插件收到 end | 通过 | [09-unreadable.png](09-unreadable.png) [07-unreadable.json](07-unreadable.json) |
| 8 | 窗口终端会话：记录开始时是 idle（还没有第一句）；/clear 换了转录文件后台账只追加、没有 revise 事件，前后每条消息恰好一次，agentSessions 记下两个 claude 会话；claude 退出码 3 结束为 failed | 通过 | [10-after-clear.png](10-after-clear.png) [08-clear.json](08-clear.json) |
| 9 | 窗口终端会话结束后上一轮的转录读取卡住 14 秒（超过重开时最多等的 10 秒）：重开时自己把上一轮结束写进台账（10s 后收到 end，status=done），再换新的仓库 sessionId；卡住的读取结束后不再往上一轮写任何东西 | 通过 | [11-restart-after-stuck.png](11-restart-after-stuck.png) [09-restart-old.json](09-restart-old.json) |
| 10 | 常驻宿主的终端会话（手机端走的路径）：记录开始是 idle；/clear 后只追加、没有 revise；等用户按键时台账仍是 running、这一轮还没导出，按键后这一轮导出、变 idle，会话上等待的说明也清掉；claude 退出码 3 结束为 failed；写入按状态顺序排队，最后一条事件是最后一句话 | 通过 | [10-host-waiting.json](10-host-waiting.json) [10-host.json](10-host.json) |
| 11 | 常驻宿主的普通 shell：命令报 working 时台账 running、报 idle 后回到 idle；被挂断（信号结束）：结束为 done，不算 failed；文件夹没有改动时不写空的 diff 制品，事件为空 | 通过 | [11-host-shell.json](11-host-shell.json) |
| 12 | 常驻宿主的会话结束后「继续」（claude 接着原会话）：换新的仓库 sessionId，上一轮的记录保持结束（failed）；新记录只有继续后的这一轮，转录里上一轮的条目不再导出；之后转录被改写变短（从头重读）：每条仍只一次，没有 revise | 通过 | [12-host-resumed.json](12-host-resumed.json) |
| 13 | 窗口终端会话跑着时 Alcove 崩溃，重启后「继续」：没人读到结尾的上一轮先在自己的仓库 sessionId 下结束（status=done），再换新的 sessionId；上一轮的记录没有新一轮的条目，新记录也没有上一轮的；之后转录被改写变短（从头重读）：每条仍只一次，没有 revise | 通过 | [13-crash-old.json](13-crash-old.json) [13-crash-new.json](13-crash-new.json) |
| 14 | 窗口终端会话被挂断时，claude 在处理 SIGHUP 时 1 秒后才往转录写一行 9 MiB（超过一次读取的上限）和最后一句回复：结束等进程真正退出后再读，读过超长的一行接着读完，最后一句进了台账，status=done | 通过 | [14-hup-last.json](14-hup-last.json) |
| 15 | 常驻宿主的终端会话被挂断时同样：claude 处理 SIGHUP 时 1 秒后才写的 9 MiB 一行和最后一句回复，结束等进程真正退出后再读，最后一句进了台账，status=done；挂断工作区前先保存了屏幕（之后打开原始画面有内容） | 通过 | [15-host-hup-last.json](15-host-hup-last.json) |
| 16 | claude 先放开终端（输出结束），1.5 秒后才以退出码 3 退出（超过终端结束时等它的 1 秒）：窗口和常驻宿主都在进程真正退出后取退出码，结束为 failed、任务上记退出码 3 | 通过 | [16-slow-exit.json](16-slow-exit.json) [16-host-slow-exit.json](16-host-slow-exit.json) |
| 17 | 常驻宿主带着运行中的会话重启（同一份数据上的新宿主 Recover）：重启时就把这条记录结束为 done，不等有人「继续」 | 通过 | [17-host-restart.json](17-host-restart.json) |
| 18 | 常驻宿主同样：结束后上一轮的转录读取卡住 14 秒，「继续」等满 10 秒后自己把上一轮结束写进台账（10s 后收到 end，status=done），换新的仓库 sessionId；卡住的读取结束后不再往上一轮写任何东西 | 通过 | [18-host-restart-stuck.json](18-host-restart-stuck.json) |
| 19 | 常驻宿主没有可问的窗口或手机，claude 在自己的终端里问权限：先答 n 再答 y；按调用 id 从转录判定（toolDenialKind=user-rejected 为 deny），台账记 deny、allow，answeredIn=terminal，reason 与窗口一致；不带调用 id 的请求当场记 unknown，claude 收到 hook 答复时 decisions.jsonl 里已有这一行 | 通过 | [19-host-approvals.json](19-host-approvals.json) |
