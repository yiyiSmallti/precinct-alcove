# 卡片等组织评审时 Alcove 重启过：要求修改仍送到原来的执行者，手为这张卡片重新打开

darwin/arm64 · precinct-daily-0.1.0-alpha.63.tgz · 2026-12-21T05:04:10Z

复现：`go test -tags e2e ./e2e -run '^TestBotReworkAfterRestart$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。Alcove、daily 插件和手是真的；返工意见按 daily 插件的做法用 session.prompt 发；执行者是登记为 codex 的假运行时进程，工作区归 e2e 假插件所有（等同组织工作区）。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 两张组织 Issue 卡片交付后等组织评审，Alcove 重启：两张卡片的手都没了，卡片仍在等评审 | PASS | map[issue-41:task-19796307-code-issue-41-owner issue-42:task-19796307-code-issue-42-owner] |
| 要求修改：daily 插件按原来的会话发返工意见，送到了原来的执行者（同一个会话收到第 2 条），日志里没有一次被拒 | PASS | 0 条被拒 |
| 手为这张卡片重新打开，接回的是原来的会话、在原来的 worktree 里（授权记录没有多出一条），手的执行者名单里有它，回合结束和交付都能回到卡片 | PASS | task-19796307-code-issue-42-owner |
| 同一个工作区里阿桂的另一张卡片没有被打开手 | PASS |  |
| 反向：不相干的插件往这个会话发消息，照旧拒绝，不打开手 | PASS | not permitted: workspace 27a1afce1542 does not belong to @test/other |
| 反向：卡片已经结束，阿桂再往原来的执行者发消息被拒，不打开手 | PASS | not permitted: workspace 27a1afce1542 does not belong to @precinct/daily |
