# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.30.tgz · precinct-cloister-0.1.0-alpha.10.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-09T13:52:51Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:60975 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1801687116/app |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下（计划：交给编码（组织）），面板上待确认，连廊上 Issue 为 awaiting | PASS | Issue 419e2ed7-71b8-4b13-a4ab-2d7519ffff06；面板 "让 Greet 说你好" awaiting_start |
| 开工之前没有卡片，远端没有 issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 | PASS |  |
| B 在面板上点开工：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区 | PASS | {ID:card-81a816b86a55 Assignee:org:code WorkspaceID:a42fc5ca8fb3 State:queued Generation:1} |
| 计划 → 实现 → 审查通过后推到 issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob） | PASS | head 83d341f7ad4c306d75c8df480790669b00b8e5b6；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 的 compare 页 | PASS | http://127.0.0.1:60981/acme/app/compare/main...issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 |
| decisions.jsonl 记下这次推送：推到 issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06、授权、所属会话 | PASS | [map[authorization:direct:org:795efff3b02340ecec59fd2e05007ccd@2026-12-09T13:52:49.644Z generation:1 head:83d341f7ad4c306d75c8df480790669b00b8e5b6 issue:419e2ed7-71b8-4b13-a4ab-2d7519ffff06 kind:code.publish outcome:pushed plugin:hand:4530970453adab011fdc9232d444c61e:org:code project:814e25d6-372b-4c15-9aa3-26e7fac0a801 remoteBranch:issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 sessionId:9ca96057-4909-4bd8-92bf-43a3f51c69bb time:2026-12-09T13:52:50.763592Z update:false url:http://127.0.0.1:60981/acme/app/compare/main...issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 via:@precinct/cloister workspace:a42fc5ca8fb3 workspaceId:a42fc5ca8fb3 worktree:code-fcde3303]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:60981/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 PR:1 SHA:83d341f7ad4c306d75c8df480790669b00b8e5b6 URL:http://127.0.0.1:60981/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 795efff3b02340ecec59fd2e05007ccd；head 83d341f7ad4c306d75c8df480790669b00b8e5b6 → 8ca734d9a8c5d9aee1cabc69a73b5968f8f1e277；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 PR:1 SHA:83d341f7ad4c306d75c8df480790669b00b8e5b6 URL:http://127.0.0.1:60981/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-419e2ed7-71b8-4b13-a4ab-2d7519ffff06 PR:1 SHA:8ca734d9a8c5d9aee1cabc69a73b5968f8f1e277 URL:http://127.0.0.1:60981/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:c815fa4c-2af2-48d8-9db4-eef543130555 Kind:code-review IssueID:419e2ed7-71b8-4b13-a4ab-2d7519ffff06 Card:card-81a816b86a55} {ID:9ca96057-4909-4bd8-92bf-43a3f51c69bb Kind:code-owner IssueID:419e2ed7-71b8-4b13-a4ab-2d7519ffff06 Card:card-81a816b86a55}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码 | PASS | 执行者请求 4 个，令牌 1 种 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
