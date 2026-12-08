# ADR 0014 第 3 期：手机端终端会话 e2e

darwin/arm64 · 2026-12-08T22:58:16Z · 假 `claude`、`codex`（e2e/faketerm）+ 真实 AlcoveKit（alcove-mobile-probe）

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 1. 配对后手机在快照里看到终端会话与实时状态 | PASS | session=term-1131a6536e03a8f0 安全码=0E26F-FA209-C6449-A32DB |
| 2. 手机发消息进终端会话，对话视图实时收到用户消息、命令、改文件与回复 | PASS | user → tool:Bash → tool:Edit → assistant |
| 3a. 终端权限请求推送到手机，点允许后 hook 收到放行并记入 decisions.jsonl | PASS | approvals=1 |
| 3b. 终端权限请求在手机点拒绝后 hook 收到拒绝并记入 decisions.jsonl | PASS |  |
| 4. 终端提问卡片在手机提交选择后原样回到 agent | PASS |  |
| 5. 手机点停止发送中断键（Esc）打断运行中的终端回合 | PASS |  |
| 6. 手机按需订阅 Mirror 原样画面，初始帧与实时增量帧经 mesh 加密送达 | PASS | 80x24 · 收到 3 帧增量 |
| 6b. 初次订阅还没回来就离开原样画面，取消订阅不落空，桌面不再生成和发送帧 | PASS | 20 次订阅后立即取消 · 被取代 20 次 · 之后收到 0 帧 |
| 7. TUI 等人操作时手机收到 needsTerminal 并拦截发消息，切到原样画面可见提示 | PASS |  |
| 8. 只读手机能看对话与原样终端画面，发消息/停止/审批/回答均被 -32041 拒绝 | PASS |  |
| 9. 终端退出后手机收到已退出状态，history.vt 还没存完（e2e 推迟保存）也能一次读到终端最后画面，之后照常存盘 | PASS | 保存推迟 4s |
| 10. Codex 终端会话在手机端显示对话视图、可发消息并可看原样画面 | PASS | session=term-3349f7317e32d167 |
| 10b. Codex 回合在工具调用后、输出前被手机停止：终端进程仍在，桌面把调用结掉，手机实时、重载后都不再显示运行中 | PASS | user → assistant → user → tool:shell(错误) → notice |
| 11. 经盲转发中继收发终端消息与 Mirror VT 画面，中继全程不可见明文 | PASS | 中继转发 31085 字节，3 帧 Mirror，零明文泄露 |
