# 常驻宿主上的终端会话：侧栏「拉取请求」

darwin/arm64 · 2026-12-17T10:19:09Z

复现：`go test -p 2 -tags e2e ./internal/shell -run '^TestSessionPRPanelResidentHostEndToEnd$' -count=1 -v`。真实常驻宿主（ServeWindows）和挂上去的窗口（UseHost），宿主里开 shell 会话；会话文件夹的 origin 是替身 Gitea，凭据同本地那条用例。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 宿主上的 shell 会话：窗口在会话文件夹里查到 #7，宿主终端画面旁边显示「拉取请求」，标题栏有「PR #7」 | FAIL | "拉取请求 #7" is not on screen; panel error "" ![](session-pr-panel/06-resident-host.png) |
| 关联存在窗口自己的数据里（host/window/session-prs.json），没写进宿主的任务列表 | PASS |  |
