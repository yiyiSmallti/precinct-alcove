# Agent 管理与切换 Agent 继续 e2e

darwin/arm64 · 2026-12-09T12:53:35Z · 假 `claude`（e2e/faketerm）、假 `qwen`（记下命令行和输入的脚本）与假 `npm` 经假登录 shell 拉起，界面在无头窗口里点。

| 验收 | 步骤 | 结果 | 证据 |
|---|---|---|---|
| 检测 | 设置 › Agent 列出登录 shell 找到的 claude、qwen，没有 gemini；npm 没列的不算可一键管理；每个 Agent 带图标 | 通过 | [01-agents-detected.png](01-agents-detected.png) [02-agents-bottom.png](02-agents-bottom.png) [03-agents-bottom-dark.png](03-agents-bottom-dark.png) |
| 安装 | 点「安装」经登录 shell 跑 npm install -g，完成后重新检测到 gemini 且可更新、卸载 | 通过 | [04-agents-installed.png](04-agents-installed.png) |
| 卸载 | 「卸载」要再点「确认卸载」才跑 npm uninstall -g，之后 gemini 不再列出 | 通过 | [06-agents-uninstalled.png](06-agents-uninstalled.png) |
| 调度 | 新会话与切换菜单列出已装的 Agent（含 qwen，不含已卸载的 gemini） | 通过 |  |
| 切换 | 点任务的运行时 › 切换 Agent 继续 › Qwen Code：qwen 在同一目录里启动，命令行带交接说明（任务、用户原话、助手回复、工具调用、git 现状） | 通过 | [08-switched-to-qwen.png](08-switched-to-qwen.png) [fake/qwen.argv](fake/qwen.argv) |
| 交接 | 原任务显示「已经切换给 Qwen Code」并拒收新消息 | 通过 | [09-old-task-handed.png](09-old-task-handed.png) |
| 拦下 | 手机发给已交接任务的消息被宿主拒收、快照带 handedTo；正在启动的任务不能切换；取消不了正在跑的一轮时不交接、原任务恢复；从任务「在终端里打开」的终端切换时，那个任务一起交出、不再收消息；交接到一半退出的任务重开后在存档里也复原；转成任务的终端在那个任务执行时不能切换 | 通过 |  |
| 再切换 | 终端里的 Qwen Code › 更多 › 切换 Agent 继续 › Claude Code：qwen 先挂断，claude 收到带 qwen 屏幕内容的交接说明 | 通过 | [10-switched-to-claude.png](10-switched-to-claude.png) [fake/claude.input](fake/claude.input) |
| 不退出 | 终端里的程序挂断后不退出（忽略 SIGHUP）：约 2 秒后被强制结束，新 Agent 等它真的退出后才启动 | 通过 |  |
