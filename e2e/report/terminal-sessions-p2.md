# 终端会话第 2 期 e2e（ADR 0014 第 2 期、验收 8；ADR 0011 在终端里接手）

darwin/arm64 · 2026-12-08T08:36:38Z · 假 `claude`（e2e/faketerm）在终端里跑；假本机执行者（e2e/fakeruntime，kind claude-code-native）每轮跑 `claude -p --resume <id>`。

截图、假程序日志、台账和 manifest 在本机 `e2e/report/terminal-sessions-p2/`（不进版本库），按上面的命令可复现。

复现：`ALCOVE_TERMINAL_P2_REPORT=$PWD/e2e/report/terminal-sessions-p2 go test -p 2 -tags e2e ./internal/shell -run TestTerminalSessionsPhase2EndToEnd -count=1`

| 验收 | 步骤 | 结果 | 证据 |
|---|---|---|---|
| 前置 | 开一个 Claude Code 终端会话，第一轮对话完成 | 通过 | `01-claude-first-turn.png` |
| 第 2 期·提问 | AskUserQuestion 的 PreToolUse 在对话视图出选择题卡片（问题、选项、「在终端里回答」） | 通过 | `02-question-card.png` |
| 第 2 期·提问 | 选「蓝色」点「提交」：hook 输出 allow + updatedInput.answers，假 claude 收到 {红色还是蓝色？: 蓝色}，不在终端里再问，留在对话视图 | 通过 | `03-question-answered.png` `fake/claude.input` |
| 第 2 期·提问 | 点「在终端里回答」：hook 不给结论，视图切到终端，在终端里答 1，提示消失 | 通过 | `04-question-in-terminal.png` `fake/claude.input` |
| 第 2 期·命令 | 输入「/」出命令菜单：内置命令（/compact、/model 标「在终端里打开」）和用户自己的 /my-cmd（标「自定义」，说明取自 front matter） | 通过 | `05-slash-menu.png` |
| 第 2 期·命令 | 输入「/my」只剩 /my-cmd；点它填进输入框，发出后原样粘贴到 TUI | 通过 | `06-slash-menu-filtered.png` `fake/claude.input` |
| 第 2 期·命令 | 发 /model（会打开 TUI 自己的选择器）后自动切到终端视图 | 通过 | `07-model-switches-to-terminal.png` |
| 第 2 期·图片 | 附一张图（文件名带空格）：复制进会话目录、路径按拖放转义、各自单独粘贴在消息前；假 claude 读到图片，转录里是 image 块；对话视图的用户消息带缩略图 | 通过 | `08-image-attached.png` `09-image-sent.png` `fake/claude.input` |
| 8 | 「转成任务」：终端里的 claude 挂断后，本机执行者以 session/resume{agentSessionId} 接上同一个 agent 会话；任务沿用终端会话的仓库 sessionId，显示之前的整段对话 | 通过 | `10-converted-to-task.png` `fake/runtime.log` |
| 8 | 任务里发一句：执行者以 claude -p --resume <同一 agent 会话> 跑这一轮，写进同一份转录 | 通过 | `11-task-turn.png` `fake/claude.args` |
| ADR 0011 | 任务上点「在终端里打开」：执行者 session/release 放开会话后，同一个终端会话以 claude --resume <同一 agent 会话> 重开；任务标为人工接手 | 通过 | `12-opened-in-terminal.png` `fake/runtime.log` `fake/claude.args` |
| ADR 0011 | 接手期间任务不收输入：自己的输入框被拒；App.HeldBy 标着接手的终端（插件、引擎的 session/prompt 据此回 ErrHeld）；执行者没有收到新的一轮 | 通过 | `13-task-held.png` |
| ADR 0011 | 终端里接着对话；对话视图里也有任务那一轮（同一份转录） | 通过 | `14-terminal-continues.png` |
| 8 | 再「转成任务」回到同一个任务（不新建），接手解除，任务又能发话 | 通过 | `15-back-to-task.png` `fake/claude.input` |
| 8 | claude.holders：同一 agent 会话先后 4 个进程（终端、-p、终端、-p），任何时刻最多一个 | 通过 | `fake/claude.holders` |
| 8 / 0013 S5 | 会话台账：终端 → 任务 → 终端写入同一个仓库 sessionId，一条记录，seq 连续 1…4，earlier 记下两边的任务 id | 通过 | `ledger.json` |
| 8 | 终端会话的 manifest.json：仓库 sessionId 不变，tasks 列出终端会话和它转成的任务 | 通过 | `claude.manifest.json` |
