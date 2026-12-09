# 组织上限 e2e：owner 的启动钩子给 PRECINCT_PERMISSION_MAX，Index 的会话不超过它

Index · darwin/arm64 · 2026-12-09T06:36:33Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 钩子的上限随 Index 进程拉起：ALCOVE_PERMISSION_MAX=ask，窗口报的运行档位是上限 | PASS | IndexMode(完全放行) = 确认每一步 |
| 任务要完全放行、上限是确认每一步：写文件先问，拒绝后不写 | PASS | 原因：改文件：/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2039115486/org-ws/cap.txt |
| 钩子去掉上限后重新拉起：同样的完全放行任务不再问，直接写 | PASS |  |
