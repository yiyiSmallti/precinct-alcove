# Bot 的执行者停下以后再取消：一次成功，不再反复重试；还在跑又没有权限的照旧拒绝

darwin/arm64 · precinct-daily-0.1.0-alpha.52.tgz · 2026-12-19T12:54:58Z

复现：`go test -tags e2e ./e2e -run '^TestBotCancelEnded$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。Alcove、daily 插件和 Index 是真的；模型是脚本化的假模型，执行者是登记为 codex 的假运行时进程，工作区归 e2e 假插件所有（等同组织工作区）。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 阿桂拿到组织 Issue 的卡片，用 code_task 在组织工作区里起了执行者，这一轮正在跑 | PASS | code-e5a6a22c-owner → task-31a62e3a-code-e5a6a22c-owner |
| Alcove 在这一轮跑到一半时重启，会话已经不在跑、卡片的手换过：daily 的取消一次成功，Cancelling 清掉，日志里没有一次被拒 | PASS | {State:failed Session:task-31a62e3a-code-e5a6a22c-owner Cancelling:false} |
| 卡片上记着的执行者，这台设备的手里已经没有（刚重启、主机还没发现手没了）：取消当作完成，不再报「没有执行者」 | PASS | task-31a62e3a-gone-1 |
| 反向：执行者还在跑——不相干的插件来取消、或阿桂在这个工作区已经不持有卡片时来取消，都照旧拒绝，执行者继续跑 | PASS | not permitted: workspace e3bee3c4a269 does not belong to hand:b3b55d92caa13f462c70d63af4a7af9f:agui |
| 执行者还在跑、阿桂持有卡片、只是手的名单里没有它了：取消真的把它停下 | PASS | task-31a62e3a-keep-1 |
| 同一个会话停下以后，阿桂不再持有卡片也能取消成功；不相干的插件仍然被拒 | PASS |  |
| 早先留下的 Cancelling 记录，卡片已结束、授权记录也没了：下次启动一次清掉 | PASS | {State:failed Session:task-31a62e3a-code-e5a6a22c-owner Cancelling:false} |
