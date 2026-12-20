# Bot 对话里的进度卡片、交付提醒和侧栏排序

darwin/arm64 · 2026-12-20T16:15:54Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBotFlowEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是假模型；方案和开工通知走宿主的 bots.post，卡片的手和执行者走 App.SandboxOpen / App.CardTaskStart，开 PR 和评审通过走宿主的 cards.update。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 还没有活时，侧栏的 bot 按名字排：老周在阿桂前面 | PASS | Loom、Mason、老周、阿桂 |
| 组织 Issue 交给阿桂：方案通过的卡片、看板卡片、手开在本机、起编码和审查两个执行者，各有开工通知；阿桂另说了一句别的 | PASS |  |
| 阿桂有活在跑，侧栏把它排到最前，老周和自带的 bot 都在它后面 | PASS | 阿桂、Loom、Mason、老周 |
| 对话里这件活只剩一张进度卡片，停在「编码」、写着编码 1 次 · 审查 1 次；方案卡片、设备那句和两条开工通知不再各占一行；阿桂说的别的话照旧 | PASS |  |
| 点「看方案」展开通过的方案，「收起方案」收回 | PASS |  |
| 点「打开任务」打开它最近的执行者任务（审查那个） | PASS |  |
| 开出 PR 等组织评审：阿桂在对话里说一句做好了、附 PR 链接，桌面提醒一次；引擎重复上报不再说第二遍 | PASS | 「工作记录列表加「导出 Excel」」做好了，已开 PR：https://gitea.example/rc001/gxqt-fdyworkbench/pulls/13，等组织评审。 |
| 进度卡片挪到最新一行：走到「组织评审」、写「等你评审」，主按钮是「去评审」（不再另有「查看 PR」），带阿桂那句做好了 | PASS |  |
| 点「去评审」直接打开这件活的 PR | PASS | https://gitea.example/rc001/gxqt-fdyworkbench/pulls/13 |
| 阿桂的设定里「手上的任务」把这件活写成「等你评审」，不是「等你确认」 | PASS |  |
| 组织评审通过：卡片五步全勾上、写「已完成」，阿桂说一句完成了 | PASS |  |
