# 思考球的端到端验证

darwin/arm64 · 2026-12-21T15:42:50Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestThinkingOrbEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时，模型是脚本作答的假模型，第二次作答由测试扣住；窗口由 ui.Tester 驱动，思考球从画面像素读出。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 点输入框 | PASS |  |
| 命令跑完、等模型下一步时，对话底下一行写「正在思考」 | PASS |  |
| 「正在思考」左边是思考球：墨迹宽过 12 像素的印记位，半秒后换了样子 | PASS | 墨迹范围 (430,173)-(445,187) → (431,172)-(446,187) |
| 系统要少动画时思考球停在一帧 | PASS | 墨迹范围 (430,173)-(445,187) |
| 回复来了、这一轮结束，「正在思考」那一行和思考球一起没了 | PASS |  |
