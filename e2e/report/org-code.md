# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.43.tgz · precinct-cloister-0.1.0-alpha.23.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-18T09:29:30Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:59280 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1811174933/app |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下并给出一份方案（执行者：编码（组织）），面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue 74a6d61e-3353-4dab-b6bb-763ef3c21c99；面板 "让 Greet 说你好" awaiting_start；方案 "组织 · Issue 方案待审核" 通过并开工、退回待分派 |
| 开工之前没有卡片，远端没有 issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 | PASS |  |
| B 在面板上点开工（即通过方案）：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区，连廊上的方案不再有按钮 | PASS | {ID:card-fc7473f3c113 Assignee:org:code WorkspaceID:f8f506bb2265 State:queued Generation:1}；方案 "组织 · Issue 方案已通过" |
| 计划 → 实现 → 审查通过后推到 issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob） | PASS | head 55f44d6d5cc241abe231ed757edae293868d3069；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 的 compare 页 | PASS | http://127.0.0.1:59284/acme/app/compare/main...issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 |
| decisions.jsonl 记下这次推送：推到 issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99、授权、所属会话 | PASS | [map[authorization:direct:org:3c0a4376b8aa35bb4cfb0c4ca91f4940@2026-12-18T09:29:27.411Z generation:1 head:55f44d6d5cc241abe231ed757edae293868d3069 issue:74a6d61e-3353-4dab-b6bb-763ef3c21c99 kind:code.publish outcome:pushed plugin:hand:c89fe50621316ebf7ecb7c437e3de362:org:code project:ab4d0a3a-31aa-4f67-8007-cfa60b347a65 remoteBranch:issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 sessionId:52479c0d-0c94-4289-9687-e8319b408e76 time:2026-12-18T09:29:29.335301Z update:false url:http://127.0.0.1:59284/acme/app/compare/main...issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 via:@precinct/cloister workspace:f8f506bb2265 workspaceId:f8f506bb2265 worktree:code-1061719b]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:59284/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 PR:1 SHA:55f44d6d5cc241abe231ed757edae293868d3069 URL:http://127.0.0.1:59284/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 3c0a4376b8aa35bb4cfb0c4ca91f4940；head 55f44d6d5cc241abe231ed757edae293868d3069 → 7f997bacb114d38ee595a84fa46706ab8ea6d585；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 PR:1 SHA:55f44d6d5cc241abe231ed757edae293868d3069 URL:http://127.0.0.1:59284/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-74a6d61e-3353-4dab-b6bb-763ef3c21c99 PR:1 SHA:7f997bacb114d38ee595a84fa46706ab8ea6d585 URL:http://127.0.0.1:59284/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:e78d4571-3f02-447e-930c-5baca80ae6e1 Kind:code-review IssueID:74a6d61e-3353-4dab-b6bb-763ef3c21c99 Card:card-fc7473f3c113} {ID:52479c0d-0c94-4289-9687-e8319b408e76 Kind:code-owner IssueID:74a6d61e-3353-4dab-b6bb-763ef3c21c99 Card:card-fc7473f3c113}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码 | PASS | 执行者请求 4 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
