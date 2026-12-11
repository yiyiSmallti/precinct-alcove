# ADR 0012 B4：跨设备执行（设备事实、候选与硬条件、sandbox_open、三处告知、停止与换一台、掉线）

darwin/arm64 · 2026-12-11T01:19:14Z

复现：`go test -tags e2e ./e2e -run '^TestBotHands$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。三个隔离数据目录的 Alcove 实例经本机盲转发中继互连，每台一根可拔的“网线”；bot 的大脑是带 bots 能力的假插件，测试经真实的边车协议替它调用 devices.candidates、sandbox.open、card.task.start；B 上的 Codex 是登记为 codex 的假运行时进程。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |

