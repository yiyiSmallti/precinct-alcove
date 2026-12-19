# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → 插件以成员身份开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.55.tgz · precinct-cloister-0.1.0-alpha.27.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-19T15:16:25Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:62892 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 已加入组织（张三），本设备「B 的设备」已获组织管理员批准，已连接。Gitea 账号：zhangsan。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae3505058816/app |
| B 克隆之后 A 往 main 推了一个提交：B 的 clone 落后于远端的默认分支 | PASS | clone 90474b3b5e8bda3a873117dc65ac53f736fc4809，main c5c6eded9e876701d9f46cbdd497f52b6cc381a8 |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue 985da252-36a2-4827-a325-4d9e13fd5602；面板 "C5ORG 让 Greet 说你好" awaiting_start；方案 "组织 · Issue 方案待审核" 通过并开工、退回待分派 |
| 开工之前没有卡片，远端没有 issue-985da252-36a2-4827-a325-4d9e13fd5602 | PASS |  |
| B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮 | PASS | {ID:card-7ae24a48cf03 Assignee:org:code WorkspaceID:f8ca3b69bff0 State:queued Generation:1}；方案 "组织 · Issue 方案已通过" |
| 编码任务的 worktree 从远端 main 起（B 克隆之后的那个提交）：cloister 插件替 Alcove 用 B 的 Gitea 令牌 fetch，替身 Gitea 没收到匿名的读；令牌不在 B 的 .git/config、插件日志和 decisions.jsonl 里 | PASS | base [c5c6eded9e876701d9f46cbdd497f52b6cc381a8]；开工后的读 GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan" |
| 计划 → 实现与自检通过后直接推到 issue-985da252-36a2-4827-a325-4d9e13fd5602（推之前执行者只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head c6c8f30474b6a3d9966743e57176d264a067aa27；简报 计划→实现与自检；执行者 [task-246ae2e6-code-3c997f20-owner]；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| cloister 插件推完就用 B 的 Gitea 令牌开了 PR：替身 Gitea 上 issue-985da252-36a2-4827-a325-4d9e13fd5602 只有这一个 PR，作者是 B、进 main、正文写着这个 Issue；PR 接口只收到一次 POST，是 B 的令牌。组织的 Index 的 Ticket 收到交付：面板上的交付就是这个 PR | PASS | PR #1 http://127.0.0.1:62895/acme/app/pulls/1（作者 zhangsan）；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token |
| decisions.jsonl 记下这次推送：推到 issue-985da252-36a2-4827-a325-4d9e13fd5602、授权、所属会话 | PASS | [map[authorization:direct:org:80e0b3ae4cf7dd0c9a47a1675494a2c9@2026-12-19T15:16:22.209Z generation:1 head:c6c8f30474b6a3d9966743e57176d264a067aa27 issue:985da252-36a2-4827-a325-4d9e13fd5602 kind:code.publish outcome:pushed plugin:hand:473a0fc61c49274cdc336051b144ab6d:org:code project:7b518973-b75f-493c-ac47-de4bf65367ff remoteBranch:issue-985da252-36a2-4827-a325-4d9e13fd5602 sessionId:7e17f20b-5b6c-410a-9037-7364591efad1 time:2026-12-19T15:16:24.340334Z update:false url:http://127.0.0.1:62895/acme/app/pulls/1 via:@precinct/cloister workspace:f8ca3b69bff0 workspaceId:f8ca3b69bff0 worktree:code-3c997f20]] |
| 连廊按分支认领插件开的 PR（webhook）：建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:62895/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-985da252-36a2-4827-a325-4d9e13fd5602 PR:1 SHA:c6c8f30474b6a3d9966743e57176d264a067aa27 URL:http://127.0.0.1:62895/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 80e0b3ae4cf7dd0c9a47a1675494a2c9；head c6c8f30474b6a3d9966743e57176d264a067aa27 → b7d3206eb83809d7f89295cdf65cda920881f44a；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-985da252-36a2-4827-a325-4d9e13fd5602 PR:1 SHA:c6c8f30474b6a3d9966743e57176d264a067aa27 URL:http://127.0.0.1:62895/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-985da252-36a2-4827-a325-4d9e13fd5602 PR:1 SHA:b7d3206eb83809d7f89295cdf65cda920881f44a URL:http://127.0.0.1:62895/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 返工推送沿用同一个 PR：替身 Gitea 上这个分支仍只有 PR #1，head 是返工的提交，PR 接口仍只收到那一次 POST | PASS | GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token |
| 主理的会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 1 个会话 [{ID:7e17f20b-5b6c-410a-9037-7364591efad1 Kind:code-owner IssueID:985da252-36a2-4827-a325-4d9e13fd5602 Card:card-7ae24a48cf03}]；主理会话 12 条事件 |
| 抓包：主理发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌 | PASS | 执行者请求 3 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
