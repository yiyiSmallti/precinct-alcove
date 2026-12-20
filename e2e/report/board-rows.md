# 看板「任务」页：一件活一行，删掉的活不再列出

darwin/arm64 · 2026-12-20T16:15:24Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestBoardRowsEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是假模型；卡片按 bot 引擎的做法放进看板，手和执行者走 App.CardTaskStart，取消走 App.CardAction；组织 Index 的单子走宿主的 tasks.upsert；删除走侧栏右键「从列表移除」。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 阿桂的三张组织 Issue 卡片和组织 Index 的单子就位；iframe 那张在本机开手起执行者 | PASS |  |
| 执行者答完这一轮 | PASS | 会话 task-ade9dbbb-iframe |
| 手开着、什么都没变时，卡片的更新时间不跟着巡检走（看板不会一直写「刚刚」） | PASS |  |
| 卡片的主人取消 iframe 那张卡片 | PASS |  |
| 任务页一件活一行：导出 Excel 在进行中写「等你评审」，它的单子没有另起一行；取消的 iframe 在已停止；没跑起来的失败在出错；卡片行不写「来自 board」 | PASS | 导出 1 行，iframe 1 行，WAR 1 行 |
| 侧栏里有执行者的任务 | PASS | 审查 iframe 方案 |
| 侧栏右键「从列表移除」 | PASS |  |
| 执行者的任务删掉后，iframe 卡片和它的单子不再列出；导出 Excel 和没跑起来的失败照旧；卡片记录本身还在（bot 的记录） | PASS | 导出 1 行，iframe 0 行，WAR 1 行 |
| panel.json 记下单子最后一次变化的时间，重启后不再显示成刚更新 | PASS |  |
