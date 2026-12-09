# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.30.tgz · precinct-cloister-0.1.0-alpha.10.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-09T10:34:33Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:51881 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 主力环境 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae3975706861/app |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下（计划：交给编码（组织）），面板上待确认，连廊上 Issue 为 awaiting | PASS | Issue 6311e6dc-9d58-4e2f-b849-7e7a9240a531；面板 "让 Greet 说你好" awaiting_start |
| 开工之前没有卡片，远端没有 issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 | PASS |  |
| B 在面板上点开工：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区 | PASS | {ID:card-58ff91feed34 Assignee:org:code WorkspaceID:8bbd76504b76 State:queued Generation:1} |
| 计划 → 实现 → 审查通过后推到 issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob） | PASS | head b7d1d13356f15f6fc20e1d652daaa8fbef3a0677；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 的 compare 页 | PASS | http://127.0.0.1:52069/acme/app/compare/main...issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 |
| decisions.jsonl 记下这次推送：推到 issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531、授权、所属会话 | PASS | [map[authorization:direct:org:e191f4de4f66a5680f60881dead4b9e2@2026-12-09T10:34:31.406Z generation:1 head:b7d1d13356f15f6fc20e1d652daaa8fbef3a0677 issue:6311e6dc-9d58-4e2f-b849-7e7a9240a531 kind:code.publish outcome:pushed plugin:hand:afd3518142fcc48b5e9f5a082d5d5bbf:org:code project:89bad228-94e6-440f-86f9-49d6bab47561 remoteBranch:issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 sessionId:77839097-a059-4a6e-865d-dce4c8e660d6 time:2026-12-09T10:34:32.516764Z update:false url:http://127.0.0.1:52069/acme/app/compare/main...issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 via:@precinct/cloister workspace:8bbd76504b76 workspaceId:8bbd76504b76 worktree:code-daee8a88]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:52069/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 PR:1 SHA:b7d1d13356f15f6fc20e1d652daaa8fbef3a0677 URL:http://127.0.0.1:52069/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket e191f4de4f66a5680f60881dead4b9e2；head b7d1d13356f15f6fc20e1d652daaa8fbef3a0677 → 5067b54f9ba6734d30348b3bbcecf53cb1bce9ed；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 PR:1 SHA:b7d1d13356f15f6fc20e1d652daaa8fbef3a0677 URL:http://127.0.0.1:52069/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-6311e6dc-9d58-4e2f-b849-7e7a9240a531 PR:1 SHA:5067b54f9ba6734d30348b3bbcecf53cb1bce9ed URL:http://127.0.0.1:52069/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:c7887365-3a7d-4a0d-8c8a-cb4b7f4c8b86 Kind:code-review IssueID:6311e6dc-9d58-4e2f-b849-7e7a9240a531 Card:card-58ff91feed34} {ID:77839097-a059-4a6e-865d-dce4c8e660d6 Kind:code-owner IssueID:6311e6dc-9d58-4e2f-b849-7e7a9240a531 Card:card-58ff91feed34}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码 | PASS | 执行者请求 4 个，令牌 1 种 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
