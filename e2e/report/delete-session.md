# 删除任务时删掉 Index 留下的对话

darwin/arm64 · 2026-12-20T05:56:51Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestDeleteTaskSessionEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；任务在窗口里新建、发消息，从侧栏菜单移除。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 任务甲在窗口里发出并答完 | PASS | 任务 chat-bb710c7adbc813e4 |
| 任务乙在窗口里发出并答完 | PASS | 任务 chat-b05539b18aae5f02 |
| 两个任务的 Index 对话都写在了 index/sessions 下 | PASS |  |
| 侧栏菜单「从列表移除」甲 | PASS |  |
| 点「撤销」甲回到列表 | PASS |  |
| 撤销后过了撤销时限：甲的任务和对话文件夹都还在 | PASS |  |
| 再从侧栏菜单移除甲 | PASS |  |
| 撤销时限过后：甲的任务记录和 index/sessions/chat-bb710c7adbc813e4 都没了 | PASS | 截图 delete-session/02-after-delete.png |
| 乙不受影响：还在侧栏、任务记录和对话文件夹都在 | PASS |  |
