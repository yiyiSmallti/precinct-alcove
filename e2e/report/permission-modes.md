# Index 任务模式和权限模式的端到端验证

darwin/arm64 · 2026-12-14T16:09:37Z

复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestPermissionModesEndToEnd$' -count=1 -v`（三个路径写绝对路径；Index 用 stage-runtime.sh 打好的）。真实 Index 运行时，模型是按「第 N 轮」脚本作答的假模型；窗口由 ui.Tester 驱动，确认卡片和问题卡片都由窗口自己回答。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 输入框旁的权限菜单列出 Index 的五个模式 | PASS | 确认每一步、自动接受编辑、计划模式、工作区内放行（默认）、完全放行 |
| 计划模式：write 被拒、命令写不进工作区 | PASS | write 结果「ERR 计划模式下不能改文件：先只读调研，用 exit_plan_mode 交计划，用户批准后再改」；bash 结果「/bin/bash: bash.txt: Operation not permitted done」；工作区在临时目录下 |
| 计划以问题卡片交给人，Markdown 渲染 | PASS | 标题「改动」、编号列表、加粗「检查」；选项三个 |
| 批准「开始做，自动接受编辑」：同一轮接着做，改文件不问、跑命令问 | PASS | 弹出的确认：["运行命令：echo ok"] |
| 批准后窗口跟着切：芯片、顶栏、存盘的任务、对话里的提示 | PASS | 任务存成 accept-edits；对话显示「计划已批准，切到「自动接受编辑」」，这一轮显示已完成 |
| 切到确认每一步：下一条消息带上模式，改文件先问 | PASS | 「改文件：<工作区>/hello.txt」 |
| 拒绝后不改，模型拿到错误 | PASS | hello.txt 仍是 hello |
| 运行中切到确认每一步：本轮下一个工具调用就生效 | PASS | 这一轮按工作区内放行开始，切换后 write 弹确认 |
| 允许后照做 | PASS | hello.txt 改成 hello3 |
| 另一台设备改模式：窗口不用重开就跟着变 | PASS | SetTaskPermission(plan) 后芯片显示计划模式 |
| 新任务刚发出、运行时还没接上就切到计划模式：这条消息按计划模式跑 | PASS | 按工作区内放行发出，同一时刻切到计划模式；write 被拒，turn4.txt 没写 |
| 正在看另一台设备时，手机改了本机任务的模式：改到本机任务上，镜像设备的同名任务不动 | PASS | 镜像设备有同 id 的任务（计划模式）；SetTaskPermission(ask) 后本机任务和侧栏是确认每一步 |
| 改另一台设备上任务的模式（完全放行→工作区内放行）没送到：芯片退回完全放行 | PASS | 真实配对的另一台设备上没有这个任务，remote.task.permission.set 失败；切换模式失败：jsonrpc -32603: 任务记录不存在 |
| 目标模式 | PASS | 新任务首轮请求继续，第二轮确认达成，提前停止。 |
| Loop 模式 | PASS | 在已有任务中执行两轮，到达上限后停止。测试间隔缩短到 500 毫秒。 |
