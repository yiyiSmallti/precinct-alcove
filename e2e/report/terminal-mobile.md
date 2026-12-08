# ADR 0014 第 3 期：手机端终端会话 e2e

darwin/arm64 · 2026-12-08T13:36:17Z · 假 `claude`、`codex`（e2e/faketerm）+ 真实 AlcoveKit（alcove-mobile-probe）

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 1. 配对后手机在快照里看到终端会话与实时状态 | PASS | session=term-868ff288e0b5c34d 安全码=62A36-420F0-4CF8E-AAD10 |
| 2. 手机发消息进终端会话，对话视图实时收到用户消息、命令、改文件与回复 | PASS | user → tool:Bash → tool:Edit → assistant |
| 3a. 终端权限请求推送到手机，点允许后 hook 收到放行并记入 decisions.jsonl | PASS | approvals=1 |
| 3b. 终端权限请求在手机点拒绝后 hook 收到拒绝并记入 decisions.jsonl | PASS |  |
| 4. 终端提问卡片在手机提交选择后原样回到 agent | PASS |  |
| 5. 手机点停止发送中断键（Esc）打断运行中的终端回合 | PASS |  |
| 6. 手机按需订阅 Mirror 原样画面，初始帧与实时增量帧经 mesh 加密送达 | PASS | 80x24 · 收到 3 帧增量 |
| 7. TUI 等人操作时手机收到 needsTerminal 并拦截发消息，切到原样画面可见提示 | PASS |  |
| 8. 只读手机能看对话与原样终端画面，发消息/停止/审批/回答均被 -32041 拒绝 | PASS |  |
| 9. 终端退出后手机收到已退出状态，仍可查看保存的终端最后画面（history.vt） | PASS |  |
| 10. Codex 终端会话在手机端显示对话视图、可发消息并可看原样画面 | PASS | session=term-0f6980227fb386dc |
| 11. 经盲转发中继收发终端消息与 Mirror VT 画面，中继全程不可见明文 | PASS | 中继转发 31141 字节，3 帧 Mirror，零明文泄露 |
