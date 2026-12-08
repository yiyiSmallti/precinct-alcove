# ADR 0010 I3：主会话对话优先 e2e

本机 darwin/arm64，2026-12-08。Alcove 分支 feat/index-i3-conversation；daily 插件取 precinct-dovetail 同名分支构建的 precinct-daily-0.1.0-alpha.30；Index 运行时由 `PRECINCT_INDEX_DIR=<precinct-index 同名分支> bash installer/stage-runtime.sh darwin-arm64` 放进 resources。模型和搜索服务是测试里的替身。命令（重任务串行、dsh 不在 PATH）：

```bash
ALCOVE_E2E_INDEX_BIN=resources/darwin-arm64/runtime/index/bin.js ALCOVE_RUNTIME_MODULES=resources/darwin-arm64/runtime/node_modules ALCOVE_E2E_NODE=resources/darwin-arm64/runtime/node DOVETAIL_DIR=../precinct-dovetail-i3 DOVETAIL_DAILY_TGZ=../precinct-dovetail-i3/plugins/alcove/daily/dist/precinct-daily-0.1.0-alpha.30.tgz ALCOVE_E2E_DOVETAIL=/nonexistent go test -p 2 -tags e2e ./e2e/ -count=1
```

全量 e2e：41 项通过、0 失败、10 项因本机没有对应环境跳过（市场、移动端、受管理 CLI、IM 集成、会话分层）。本人的消息不再以候选卡到主会话后，TestDaily、TestDailyMore、TestDailyManage、TestDailyTidy、TestADE、TestBots、TestCoding、TestIndexIdentity 照样通过（测试里的假模型同时认对话标题和候选卡）。处理 dovetail#85 的 Codex 意见、rebase 到 main df702f4（B4 已合）之后，重跑 TestConversation、TestBots、TestDaily、TestDailyMore、TestDailyManage、TestDailyTidy、TestADE、TestCoding、TestIndexIdentity，全部通过；TestConversation 多了一步附件重名。e2e/report/ 在 .gitignore 里，这里存一份 conversation.md 的副本（重跑后的）。

## dsh：未安装 · ADR 0010 I3：主会话对话优先——Alcove 与飞书直接回答、联网、附件、改文件开任务、组织企微仍走候选卡

darwin/arm64 · 2026-12-08T09:10:07Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 安装 daily 并握手 | PASS |  |
| Alcove 对话里说一句：主会话收到的是带「[Alcove · 时间 · trigger_id]」标题的原话，不是候选卡；回合结束的正文回到对话视图 | PASS |  |
| 主会话的工具：有 read、subagent、web_search、web_fetch，没有 write、edit、bash（子 agent 继承同一张表） | PASS | read web_search web_fetch subagent orchestrator_read orchestrator_route orchestrator_ticket_retry orchestrator_ticket_split card_create orchestrator_ticket_request_status orchestrator_ticket_note orchestrator_trigger_requeue orchestrator_eval orchestrator_eval_read orchestrator_eval_decide orchestrator_reply orchestrator_thread_unsubscribe orchestrator_settings_save orchestrator_policy_sync orchestrator_prompts_save memory_write memory_read memory_forget memory_tidy skill_propose profile_note persona_propose automation_propose todo_add todo_list todo_set schedule_create schedule_list schedule_cancel code_task skill |
| 飞书私聊绑定后说一句：主会话收到「[飞书 · …]」原话，回答回到飞书那条消息下，不进 Alcove 对话视图 | PASS |  |
| 问一个要联网的问题：主会话调用 web_search，回答引用了搜索服务返回的标题和链接 | PASS |  |
| 对话里带一个附件：插件把文件存进 bot 工作区 attachments/，主会话用 read 读这份副本并据此回答 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2413901771/data/bot/attachments/c-3/会议纪要.txt |
| 附件重名（report.txt 两个、3-report.txt、report.txt.part）：四份都留下，内容各不相同，互不覆盖 | PASS | 3-report.txt、4-report.txt、report.txt、report.txt.part |
| 让她改文件：主会话不自己改（没有写工具），用 orchestrator_route 开任务，确认语回到对话视图 | PASS | ticket 9533b78d175120c303202c568723a44c |
| 组织企微消息经 org 链路进组织 bot：模型收到的是 kind candidate 的候选卡片，不是对话；回复经 org.send 回企微 | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
