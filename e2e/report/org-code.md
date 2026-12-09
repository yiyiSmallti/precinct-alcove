# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.30.tgz · precinct-cloister-0.1.0-alpha.10.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-09T11:24:29Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:60914 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2793449195/app |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下（计划：交给编码（组织）），面板上待确认，连廊上 Issue 为 awaiting | PASS | Issue ff09c2ad-de8f-4884-b0fa-6a2317b2fdca；面板 "让 Greet 说你好" awaiting_start |
| 开工之前没有卡片，远端没有 issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca | PASS |  |
| B 在面板上点开工：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区 | PASS | {ID:card-eea067af5c4d Assignee:org:code WorkspaceID:b95400c40df2 State:queued Generation:1} |
| 计划 → 实现 → 审查通过后推到 issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob） | PASS | head eb6bee646bc1cdaf8314343516ddac5a844903a9；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca 的 compare 页 | PASS | http://127.0.0.1:61018/acme/app/compare/main...issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca |
| decisions.jsonl 记下这次推送：推到 issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca、授权、所属会话 | PASS | [map[authorization:direct:org:ce07d149865961ba5ff4f4e305acc957@2026-12-09T11:24:27.144Z generation:1 head:eb6bee646bc1cdaf8314343516ddac5a844903a9 issue:ff09c2ad-de8f-4884-b0fa-6a2317b2fdca kind:code.publish outcome:pushed plugin:hand:91f758cbe97ddc569e5576a09ded3b55:org:code project:c54dc138-0e43-4d65-aa73-2b016ae65b03 remoteBranch:issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca sessionId:6ab11788-cdaf-42c5-90a3-2275dedb01e1 time:2026-12-09T11:24:28.408491Z update:false url:http://127.0.0.1:61018/acme/app/compare/main...issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca via:@precinct/cloister workspace:b95400c40df2 workspaceId:b95400c40df2 worktree:code-01e34439]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:61018/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca PR:1 SHA:eb6bee646bc1cdaf8314343516ddac5a844903a9 URL:http://127.0.0.1:61018/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket ce07d149865961ba5ff4f4e305acc957；head eb6bee646bc1cdaf8314343516ddac5a844903a9 → 9e0640d19078151edf5c7701f995b6c4100904f4；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca PR:1 SHA:eb6bee646bc1cdaf8314343516ddac5a844903a9 URL:http://127.0.0.1:61018/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-ff09c2ad-de8f-4884-b0fa-6a2317b2fdca PR:1 SHA:9e0640d19078151edf5c7701f995b6c4100904f4 URL:http://127.0.0.1:61018/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:b649c227-9e7a-4717-b5b9-98657c5b9409 Kind:code-review IssueID:ff09c2ad-de8f-4884-b0fa-6a2317b2fdca Card:card-eea067af5c4d} {ID:6ab11788-cdaf-42c5-90a3-2275dedb01e1 Kind:code-owner IssueID:ff09c2ad-de8f-4884-b0fa-6a2317b2fdca Card:card-eea067af5c4d}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码 | PASS | 执行者请求 4 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
