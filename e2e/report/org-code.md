# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → 插件以成员身份开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.63.tgz · precinct-cloister-0.1.0-alpha.32.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-21T03:43:13Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:54615 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 已加入组织（张三），本设备「B 的设备」已获组织管理员批准，已连接。Gitea 账号：zhangsan。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae3502068661/app |
| B 克隆之后 A 往 main 推了一个提交：B 的 clone 落后于远端的默认分支 | PASS | clone b57b1d6e418dbff53b7faad346df0b5a85697dea，main 6ae31af110d852d79502dc6bd4d1b8162cf8c7c0 |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue df23fa07-4986-4826-989e-bcf85ada5c31；面板 "C5ORG 让 Greet 说你好" awaiting_start；方案 "组织 · Issue 方案待审核" 通过并开工、退回待分派 |
| 开工之前没有卡片，远端没有 issue-df23fa07-4986-4826-989e-bcf85ada5c31 | PASS |  |
| B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮 | PASS | {ID:card-dbcc74765b77 Assignee:org:code WorkspaceID:5acca28b6709 State:queued Generation:1}；方案 "组织 · Issue 方案已通过" |
| 编码任务的 worktree 从远端 main 起（B 克隆之后的那个提交）：cloister 插件替 Alcove 用 B 的 Gitea 令牌 fetch，替身 Gitea 没收到匿名的读；令牌不在 B 的 .git/config、插件日志和 decisions.jsonl 里 | PASS | base [6ae31af110d852d79502dc6bd4d1b8162cf8c7c0]；开工后的读 GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan" |
| 计划 → 实现与自检通过后直接推到 issue-df23fa07-4986-4826-989e-bcf85ada5c31（推之前执行者只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head a141410423e107ce10752053d55b31b988ef9b0e；简报 计划→实现与自检；执行者 [task-247db970-code-02b56f72-owner]；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| cloister 插件推完就用 B 的 Gitea 令牌开了 PR：替身 Gitea 上 issue-df23fa07-4986-4826-989e-bcf85ada5c31 只有这一个 PR，作者是 B、进 main、正文写着这个 Issue；PR 接口只收到一次 POST，是 B 的令牌。组织的 Index 的 Ticket 收到交付：面板上的交付就是这个 PR | PASS | PR #1 http://127.0.0.1:54618/acme/app/pulls/1（作者 zhangsan）；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token |
| decisions.jsonl 记下这次推送：推到 issue-df23fa07-4986-4826-989e-bcf85ada5c31、授权、所属会话 | PASS | [map[authorization:direct:org:05448a9708671478bb9856e62b244cda@2026-12-21T03:43:10.689Z generation:1 head:a141410423e107ce10752053d55b31b988ef9b0e issue:df23fa07-4986-4826-989e-bcf85ada5c31 kind:code.publish outcome:pushed plugin:hand:cd88ed7bc3cf9d7de449b2cdfe1b3f6c:org:code project:21ec725e-7e4a-434a-b3a9-1c915c1deb03 remoteBranch:issue-df23fa07-4986-4826-989e-bcf85ada5c31 sessionId:e98f3829-fe1c-406b-8bc8-7e593f13c56c time:2026-12-21T03:43:12.093952Z update:false url:http://127.0.0.1:54618/acme/app/pulls/1 via:@precinct/cloister workspace:5acca28b6709 workspaceId:5acca28b6709 worktree:code-02b56f72]] |
| 连廊按分支认领插件开的 PR（webhook）：建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:54618/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-df23fa07-4986-4826-989e-bcf85ada5c31 PR:1 SHA:a141410423e107ce10752053d55b31b988ef9b0e URL:http://127.0.0.1:54618/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 05448a9708671478bb9856e62b244cda；head a141410423e107ce10752053d55b31b988ef9b0e → 2f35c023d4b3ac1b943e616d6e184126f7ad62a1；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-df23fa07-4986-4826-989e-bcf85ada5c31 PR:1 SHA:a141410423e107ce10752053d55b31b988ef9b0e URL:http://127.0.0.1:54618/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-df23fa07-4986-4826-989e-bcf85ada5c31 PR:1 SHA:2f35c023d4b3ac1b943e616d6e184126f7ad62a1 URL:http://127.0.0.1:54618/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 返工推送沿用同一个 PR：替身 Gitea 上这个分支仍只有 PR #1，head 是返工的提交，PR 接口仍只收到那一次 POST | PASS | GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token |
| 主理的会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 1 个会话 [{ID:e98f3829-fe1c-406b-8bc8-7e593f13c56c Kind:code-owner IssueID:df23fa07-4986-4826-989e-bcf85ada5c31 Card:card-dbcc74765b77}]；主理会话 12 条事件 |
| 抓包：主理发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌 | PASS | 执行者请求 3 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 对话里「看改动」：连廊插件用 B 的 Gitea 令牌读 PR #1 的差异，是第 2 轮 head 的、有 greet.go 改成「你好，世界」 | PASS | 302 字节 |
| 对话里「合并」：连廊插件用 B 的 Gitea 令牌合并这个 PR，main 上有了修改；连廊收到 webhook 把 Issue 记为完成、第 2 轮交付单为 merged | PASS | GET /api/v1/repos/acme/app/pulls/1.diff zhangsan/token 200；POST /api/v1/repos/acme/app/pulls/1/merge zhangsan/token 200；Issue completed；merged |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
