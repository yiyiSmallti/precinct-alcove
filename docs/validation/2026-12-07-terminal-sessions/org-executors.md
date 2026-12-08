# 执行者与组织工作区 e2e：两种模式、只读与封锁、task.start 复核（SPEC 3.1/3.4）

Alcove · darwin/arm64 · 2026-12-07T19:33:08Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 准备：组织工作区挂上 owner 插件，三个假执行者登记（托管/本机/非只读） | PASS |  |
| 托管执行者：组织路由精确翻译成 ALCOVE_CUSTOM_*，钩子变量透传，SOUL 在 | PASS |  |
| 本机执行者：只有桥接等宿主变量，SOUL/凭据/钩子变量一律不注入 | PASS |  |
| 只读策略生效：已运行的托管执行者以只读环境重新启动 | PASS |  |
| 只读策略生效：已运行的本机执行者以只读环境重新启动 | PASS |  |
| 只读期间：没声明 readOnly 的执行者被拒绝「执行者 假读写 做不到只读…」 | PASS | 执行者 假读写 做不到只读，工作区只读期间不在组织工作区里拉起 |
| 只读期间：终端会话的登录 shell 被拒绝；Claude Code 等会话层（ADR 0015）上线 | PASS | 执行者 终端 做不到只读，工作区只读期间不在组织工作区里拉起 / 工作区只读期间暂时不能开终端会话（会话层上线后可以） |
| PRECINCT_ORG_BLOCKED：每个执行者（含本机）都带着原因被拒绝 | PASS |  |
| PRECINCT_ORG_BLOCKED：终端会话（Claude Code、Codex、终端）的入口带着原因不可用 | PASS | 租约被收回 |
| 钩子失败：每个执行者（含本机）都被拒绝 | PASS |  |
| 钩子失败：终端会话的入口不可用 | PASS | 启动钩子失败：jsonrpc -32603: open /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae4041152689/hook.json: no such file or directory |
| 组织允许时：组织工作区里可以开终端会话 | PASS |  |
| owner task.start 进自己的组织工作区：免确认卡，分支 alcove/issue-42 | PASS | alcove/issue-42 |
| 启动时复核：只读期间非只读执行者的 task.start 回 accepted:false | PASS | 执行者 假读写 做不到只读，工作区只读期间不在组织工作区里拉起 |
| 别人的/个人工作区 workspaceId：拒绝（不免确认） | PASS |  |
| executors.local.enabled=false：每个执行者（含本机）都被拒绝 | PASS |  |
| executors.local.enabled=false：终端会话的入口不可用并说明原因 | PASS | 组织策略关闭了本机执行（executors.local.enabled=false），组织工作区里不能开终端会话 |
| runtime.providers：全量清单含内置与三个假执行者，mode/readOnly/ready/builtin/localEnabled 齐全 | PASS |  |
| onProvidersChanged：登记新执行者后边车收到全量清单通知 | PASS |  |
| 登记执行者：通知界面刷新可选清单 | PASS |  |
| 移除执行者：通知界面刷新可选清单 | PASS |  |
| 组织插件应答但未提供模型路由：本机执行者可以启动 | PASS |  |
| 组织插件已安装但离线：拒绝再次打开本机执行者 | PASS |  |
