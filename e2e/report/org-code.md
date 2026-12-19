# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.52.tgz · precinct-cloister-0.1.0-alpha.26.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-19T13:06:01Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:60806 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 连廊给你开了 Gitea 账号 zhangsan；你在 Gitea 上另有账号的话，授权后改用它推送 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2463513828/app |
| B 克隆之后 A 往 main 推了一个提交：B 的 clone 落后于远端的默认分支 | PASS | clone e03de5790ab451e87cd8ea4c5263b74465e4a899，main 250af12a591e6f52d70b28194766abe948bf0dee |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue 9281a252-79db-43d6-a150-19f36a4cbff4；面板 "C5ORG 让 Greet 说你好" awaiting_start；方案 "组织 · Issue 方案待审核" 通过并开工、退回待分派 |
| 开工之前没有卡片，远端没有 issue-9281a252-79db-43d6-a150-19f36a4cbff4 | PASS |  |
| B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮 | PASS | {ID:card-88470e8996ab Assignee:org:code WorkspaceID:8842db0622b7 State:queued Generation:1}；方案 "组织 · Issue 方案已通过" |
| 编码任务的 worktree 从远端 main 起（B 克隆之后的那个提交）：cloister 插件替 Alcove 用 B 的 Gitea 令牌 fetch，替身 Gitea 没收到匿名的读；令牌不在 B 的 .git/config、插件日志和 decisions.jsonl 里 | PASS | base [250af12a591e6f52d70b28194766abe948bf0dee]；开工后的读 GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan" |
| 计划 → 实现与自检通过后直接推到 issue-9281a252-79db-43d6-a150-19f36a4cbff4（推之前执行者只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head 9ddf3ec4f13a478371d94ba7878dbd55367bbd61；简报 计划→实现与自检；执行者 [task-d7f06e3f-code-8aaf183c-owner]；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-9281a252-79db-43d6-a150-19f36a4cbff4 的 compare 页 | PASS | http://127.0.0.1:60808/acme/app/compare/main...issue-9281a252-79db-43d6-a150-19f36a4cbff4 |
| decisions.jsonl 记下这次推送：推到 issue-9281a252-79db-43d6-a150-19f36a4cbff4、授权、所属会话 | PASS | [map[authorization:direct:org:9ced10f696d4cb13725b5a07f15ddf74@2026-12-19T13:05:58.554Z generation:1 head:9ddf3ec4f13a478371d94ba7878dbd55367bbd61 issue:9281a252-79db-43d6-a150-19f36a4cbff4 kind:code.publish outcome:pushed plugin:hand:88eaf291823825ddb636be2ff74f60aa:org:code project:c9a32405-8901-41ee-992d-4502f59c23cf remoteBranch:issue-9281a252-79db-43d6-a150-19f36a4cbff4 sessionId:cbe3ee16-98e3-4ece-af6b-64972bc6cc45 time:2026-12-19T13:06:00.160681Z update:false url:http://127.0.0.1:60808/acme/app/compare/main...issue-9281a252-79db-43d6-a150-19f36a4cbff4 via:@precinct/cloister workspace:8842db0622b7 workspaceId:8842db0622b7 worktree:code-8aaf183c]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:60808/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-9281a252-79db-43d6-a150-19f36a4cbff4 PR:1 SHA:9ddf3ec4f13a478371d94ba7878dbd55367bbd61 URL:http://127.0.0.1:60808/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 9ced10f696d4cb13725b5a07f15ddf74；head 9ddf3ec4f13a478371d94ba7878dbd55367bbd61 → 055a894224385ef82a45c53059dc777bcc3b853c；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-9281a252-79db-43d6-a150-19f36a4cbff4 PR:1 SHA:9ddf3ec4f13a478371d94ba7878dbd55367bbd61 URL:http://127.0.0.1:60808/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-9281a252-79db-43d6-a150-19f36a4cbff4 PR:1 SHA:055a894224385ef82a45c53059dc777bcc3b853c URL:http://127.0.0.1:60808/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理的会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 1 个会话 [{ID:cbe3ee16-98e3-4ece-af6b-64972bc6cc45 Kind:code-owner IssueID:9281a252-79db-43d6-a150-19f36a4cbff4 Card:card-88470e8996ab}]；主理会话 11 条事件 |
| 抓包：主理发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌 | PASS | 执行者请求 3 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
