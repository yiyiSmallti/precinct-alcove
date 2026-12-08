# 会话导出 e2e：session_export、onSessionChanged、sessions.read/list、本机脱敏、审批带会话 id（ADR 0013 S1）

Index · darwin/arm64 · 2026-12-08T01:53:12Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 个人工作区：插件调 sessions.list / read / configure 一律 -32030（宿主不留后门） | PASS | result 3 err -32030 / result 4 err -32030 / result 5 err -32030 |
| 提示行：组织工作区输入框上方显示插件给的提示，个人工作区没有 | PASS | 这个工作区里的会话会上传到连廊（E2E 组织） |
| 组织工作区任务跑三回合：每回合结束收到 onSessionChanged(turn)，seq 递增，会话 id 是仓库自己的 UUID | PASS | sessionId=b5fa24b3-566b-4f0d-9d86-40e821312878 seq=[3 6 12] |
| sessions.read：清单 + 事件，seq 从 1 连续到 lastSeq | PASS | 12 条事件，清单 task |
| 本机脱敏：假 sk- 密钥成 {{SECRET_…}}、手机号成 {{PHONE_…}}、钩子注入的密钥按名字替换，原文一处都不出现 | PASS | 规则 alcove-sessions/1+gatehouse-rules/1，命中 map[KNOWN_SECRET:3 PHONE:3 SECRET:3] |
| 思考内容缺省不传：reasoning 事件只留占位，seq 不断 | PASS | 4 条思考 |
| 审批：越界写的审批作为 approval 事件进这个会话，decisions.jsonl 那一行带 workspaceId 和 sessionId | PASS | write → allow |
| 分页与对账：fromSeq/limit 翻页带 more，sessions.list 给出会话与最新 seq | PASS |  |
| 账本落盘前已按名字替换钩子注入的密钥；运行时退出后再读仍不出现原文 | PASS |  |
| 崩溃恢复：账本已写、索引未写时，重启后接着账本尾的 seq 编号，残行截掉，不重号 | PASS | 账本尾 [12 13 14] |
| 个人工作区的会话不进账本、不发通知 | PASS |  |
| 工作区脱离组织：账本删除，之后迟到的写入不会把它建回来 | PASS |  |
