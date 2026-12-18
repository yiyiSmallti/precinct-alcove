# Bot 卡片的待处理归属：侧栏、看板、审批和通知

darwin/arm64 · 2026-12-18T13:58:58Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBotCardPendingEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；bot 的卡片、手和执行者走 App.CardTaskStart（bot 引擎调用的同一个入口）；窗口由 ui.Tester 驱动，审批由窗口自己拒绝。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 阿桂的卡片在本机开手，起一个 Index 执行者 | PASS |  |
| 执行者的写入请求到了窗口 | PASS | 会话 task-5276d9bd-review-portal |
| 审批进窗口时请求重画（窗口的 Update 队列） | PASS |  |
| 侧栏：Index 一行不带这条审批，阿桂的头像带徽标 | PASS | 截图 bot-card-pending/01-sidebar.png；看板徽标仍是全部待处理（1） |
| 看板：卡片读「等你确认」，卡片记录仍是进行中 | PASS | 截图 bot-card-pending/02-board.png |
| 待处理：审批卡片写阿桂和卡片原标题 | PASS | 截图 bot-card-pending/03-approval.png |
| 桌面通知：审批写「阿桂 · 卡片标题」 | PASS | 桌面收到：{"body":"有操作等你审批","subtitle":"门户","title":"阿桂 · 门户首页嵌入辅导员工作台入口"} |
| 在待处理里拒绝 | PASS |  |
| 拒绝后卡片回到进行中，阿桂的徽标消失 | PASS |  |
| 执行者拿到拒绝后答完这一轮 | PASS |  |
| 执行者的开工和这一轮结束不上桌面，也不发给手机 | PASS | 桌面收到：{"body":"有操作等你审批","subtitle":"门户","title":"阿桂 · 门户首页嵌入辅导员工作台入口"}；这个会话发出的提醒：approval:有操作等你审批 |
