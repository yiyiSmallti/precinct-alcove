# Bot 卡片的待处理归属：侧栏、看板、审批和通知

darwin/arm64 · 2026-12-18T14:26:48Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBotCardPendingEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；bot 的卡片、手和执行者走 App.CardTaskStart（bot 引擎调用的同一个入口）；窗口由 ui.Tester 驱动，审批由窗口自己拒绝。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 阿桂的卡片在本机开手，起一个 Index 执行者 | PASS |  |
| 执行者的写入请求到了窗口 | PASS | 会话 task-6e726210-review-portal |
| 审批进窗口时请求重画（窗口的 Update 队列） | PASS |  |
| 侧栏：Index 一行不带这条审批，阿桂的头像带徽标 | PASS | 截图 bot-card-pending/01-sidebar.png；看板徽标仍是全部待处理（1） |
| 看板：卡片一行读「等你确认」、归阿桂、带去处理，执行者不另列一行；卡片记录仍是进行中 | PASS | 截图 bot-card-pending/02-board.png；等你 1 行，归阿桂，去处理 1 |
| 待处理：审批写阿桂和卡片原标题，标题下一行是「卡片标题 · 阿桂」 | PASS | 截图 bot-card-pending/03-approval.png |
| 桌面通知：审批写「阿桂 · 卡片标题」 | PASS | 桌面收到：{"body":"有操作等你审批","subtitle":"门户","title":"阿桂 · 门户首页嵌入辅导员工作台入口"} |
| 任务页：标题栏写「返回 阿桂」，侧栏这一行归阿桂 | PASS | 截图 bot-card-pending/05-task.png |
| 在待处理里拒绝 | PASS |  |
| 拒绝后卡片回到进行中，阿桂的徽标消失 | PASS |  |
| 执行者拿到拒绝后答完这一轮 | PASS |  |
| 执行者的开工和这一轮结束不上桌面，也不发给手机 | PASS | 桌面收到：{"body":"有操作等你审批","subtitle":"门户","title":"阿桂 · 门户首页嵌入辅导员工作台入口"}；这个会话发出的提醒：approval:有操作等你审批 |
| daily 插件推来 Issue 的计划确认（executor bot:agui，开工/退回） | PASS |  |
| 计划确认进了待处理 | PASS |  |
| 计划确认归阿桂：阿桂的请求和徽标各 1，Index 一行只有 bot:ghost 那条；看板上这一行归阿桂 | PASS | 截图 bot-card-pending/06-plan-sidebar.png；阿桂徽标 1，Index 的份 1（没有这个 Bot 的计划），bot:ghost 一行归 日常助手 |
| 待处理：计划确认写阿桂和 Issue 原标题，来自阿桂，带开工和退回 | PASS | 截图 bot-card-pending/07-plan-pending.png |
| 桌面通知：计划确认写「阿桂 · Issue 标题」，bot:ghost 那条仍写插件 | PASS | 桌面收到：{"body":"有操作等你审批","subtitle":"门户","title":"阿桂 · 门户首页嵌入辅导员工作台入口"}；{"body":"没有这个 Bot 的计划","subtitle":"等你确认开工","title":"日常助手"}；{"body":"计划：新增导出接口，按学期分页。","subtitle":"等你确认开工","title":"阿桂 · 教务系统成绩导出接口改造"} |
