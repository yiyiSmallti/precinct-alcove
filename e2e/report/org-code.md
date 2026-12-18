# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.44.tgz · precinct-cloister-0.1.0-alpha.23.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-18T10:03:13Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:62562 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 已加入组织（张三），本设备「B 的设备」已获组织管理员批准，已连接。Gitea 账号：zhangsan。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae274963753/app |
| B 克隆之后 A 往 main 推了一个提交：B 的 clone 落后于远端的默认分支 | PASS | clone 2db5e82cbc648543b49f1ad9b1a5d030c3f160ea，main 03dcff9ea3d821904cdb96cf849ee0c5140d7e9f |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue c1e19d91-fc41-43ca-b930-7fba8fbaae26；面板 "让 Greet 说你好" awaiting_start；方案 "组织 · Issue 方案待审核" 通过并开工、退回待分派 |
| 开工之前没有卡片，远端没有 issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 | PASS |  |
| B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮 | PASS | {ID:card-dd3176f72d11 Assignee:org:code WorkspaceID:8758add1ea1d State:queued Generation:1}；方案 "组织 · Issue 方案已通过" |
| 编码任务的 worktree 从远端 main 起（B 克隆之后的那个提交）：cloister 插件替 Alcove 用 B 的 Gitea 令牌 fetch，替身 Gitea 没收到匿名的读；令牌不在 B 的 .git/config、插件日志和 decisions.jsonl 里 | PASS | base [03dcff9ea3d821904cdb96cf849ee0c5140d7e9f]；开工后的读 GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan"；GET /acme/app.git/info/refs?service=git-upload-pack 200 user="zhangsan"；POST /acme/app.git/git-upload-pack 200 user="zhangsan" |
| 计划 → 实现 → 审查通过后推到 issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26：cloister 插件用 B 的 Gitea 令牌推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head cd6d2cc909a2e1d324d36d66c1bfdc504384147b；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 的 compare 页 | PASS | http://127.0.0.1:62767/acme/app/compare/main...issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 |
| decisions.jsonl 记下这次推送：推到 issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26、授权、所属会话 | PASS | [map[authorization:direct:org:ff4d0749322f708cfdbe52913df8a59d@2026-12-18T10:03:10.640Z generation:1 head:cd6d2cc909a2e1d324d36d66c1bfdc504384147b issue:c1e19d91-fc41-43ca-b930-7fba8fbaae26 kind:code.publish outcome:pushed plugin:hand:cfb88c6a6706e93c3d33fb34fb8c1cde:org:code project:c8ceedf4-cef4-40ce-bcdf-9ad826dae394 remoteBranch:issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 sessionId:483b13bf-ec17-4c8c-9cb3-e0829a6eeda8 time:2026-12-18T10:03:12.239012Z update:false url:http://127.0.0.1:62767/acme/app/compare/main...issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 via:@precinct/cloister workspace:8758add1ea1d workspaceId:8758add1ea1d worktree:code-ace3dd95]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:62767/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 PR:1 SHA:cd6d2cc909a2e1d324d36d66c1bfdc504384147b URL:http://127.0.0.1:62767/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket ff4d0749322f708cfdbe52913df8a59d；head cd6d2cc909a2e1d324d36d66c1bfdc504384147b → d56fd2c910eeac7fde8c078fecf92d4277521f4c；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 PR:1 SHA:cd6d2cc909a2e1d324d36d66c1bfdc504384147b URL:http://127.0.0.1:62767/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-c1e19d91-fc41-43ca-b930-7fba8fbaae26 PR:1 SHA:d56fd2c910eeac7fde8c078fecf92d4277521f4c URL:http://127.0.0.1:62767/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:2ecd2046-c3c1-429c-8cc0-c308e27d4e0b Kind:code-review IssueID:c1e19d91-fc41-43ca-b930-7fba8fbaae26 Card:card-dd3176f72d11} {ID:483b13bf-ec17-4c8c-9cb3-e0829a6eeda8 Kind:code-owner IssueID:c1e19d91-fc41-43ca-b930-7fba8fbaae26 Card:card-dd3176f72d11}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌 | PASS | 执行者请求 4 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
