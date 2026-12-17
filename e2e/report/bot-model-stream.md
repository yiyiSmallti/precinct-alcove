# dsh：未安装 · bot 选择模型与回复流式输出

darwin/arm64 · 2026-12-09T15:59:32Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 安装 daily：它做 gamma 的大脑 | PASS |  |
| 没选模型时，gamma 的请求用默认服务的模型 deepseek-v4-flash | PASS |  |
| 给 gamma 选 deepseek-v4-pro；选一个服务没启用的模型被拒绝 | PASS | 拒绝原因：「假模型」没有启用模型 no-such-model |
| gamma 的大脑忙完这一轮后，按新模型重启（或已退出等下次按新模型起） | PASS |  |
| 下一条消息起，gamma 的请求用选的 deepseek-v4-pro | PASS | deepseek-v4-pro |
| gamma 写回复时，对话里的草稿逐段变长、都是最终回复的前缀；消息到了草稿就消失 | PASS | 6 段草稿（5 段在变长），清除 1 次；最后一段「收到「第二句」。这是一段故意写长的回复，好让它分成好几段流过来：第一段、第二段、第三段、第四段，最后一段到这里结束。」 |
| 改回跟随默认后，gamma 回到 deepseek-v4-flash | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
