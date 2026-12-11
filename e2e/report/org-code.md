# dsh：未安装 · C5 组织代码类 Issue 与 S5 编码会话进会话仓库：派给 B → 计划 → 待确认 → 开工 → 成员凭据推代次分支 → compare 页开 PR、认领建交付单 → 要求修改 → 同一 Ticket 返工；抓包核对执行者没有组织令牌

darwin/arm64 · precinct-daily-0.1.0-alpha.30.tgz · precinct-cloister-0.1.0-alpha.10.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-09T13:57:28Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:62717 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2107011451/app |
| A 建 acme/app 的代码类 Issue 派给 B；B 这里组织的 Index 接下（计划：交给编码（组织）），面板上待确认，连廊上 Issue 为 awaiting | PASS | Issue 13508629-1d7e-4c3b-a24e-8b2003a45c9d；面板 "让 Greet 说你好" awaiting_start |
| 开工之前没有卡片，远端没有 issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d | PASS |  |
| B 在面板上点开工：组织的 Index 把 Issue 交给编码（组织），一张带 Issue 的卡片放在 acme/app 的工作区 | PASS | {ID:card-b77bd5ffee19 Assignee:org:code WorkspaceID:93e0e3f1a03e State:queued Generation:1} |
| 计划 → 实现 → 审查通过后推到 issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d：cloister 插件用成员本机的 git 推，替身 Gitea 拒绝匿名推送，收下的推送认证身份都是 B（bob） | PASS | head 14493b1d580267ed8ff7583d5061600992612b47；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 组织的 Index 的 Ticket 收到交付：面板上的交付是 issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d 的 compare 页 | PASS | http://127.0.0.1:62722/acme/app/compare/main...issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d |
| decisions.jsonl 记下这次推送：推到 issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d、授权、所属会话 | PASS | [map[authorization:direct:org:386cba2d7bdbeff0792502d4f1ab3b06@2026-12-09T13:57:26.286Z generation:1 head:14493b1d580267ed8ff7583d5061600992612b47 issue:13508629-1d7e-4c3b-a24e-8b2003a45c9d kind:code.publish outcome:pushed plugin:hand:69ff479ffeb1fdd7efd0ac58ba32b138:org:code project:630cb88e-7f00-42ea-a3dc-edf09e7ea73e remoteBranch:issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d sessionId:19868f7f-466e-48d6-9456-41e78b920179 time:2026-12-09T13:57:27.398095Z update:false url:http://127.0.0.1:62722/acme/app/compare/main...issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d via:@precinct/cloister workspace:93e0e3f1a03e workspaceId:93e0e3f1a03e worktree:code-ac71ce40]] |
| B 在 compare 页开 PR：webhook 按分支认领，建第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:62722/acme/app/pulls/1；[{Round:1 Generation:1 State:open Reference:{Branch:issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d PR:1 SHA:14493b1d580267ed8ff7583d5061600992612b47 URL:http://127.0.0.1:62722/acme/app/pulls/1}}] |
| A 在 PR 上要求修改：同一 Ticket、同一张卡片返工，修正快进推到同一分支，第 2 轮交付单 | PASS | ticket 386cba2d7bdbeff0792502d4f1ab3b06；head 14493b1d580267ed8ff7583d5061600992612b47 → 7643e04a90f300b5a1141fe68d47bf53908ce449；[{Round:1 Generation:1 State:changes_requested Reference:{Branch:issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d PR:1 SHA:14493b1d580267ed8ff7583d5061600992612b47 URL:http://127.0.0.1:62722/acme/app/pulls/1}} {Round:2 Generation:1 State:open Reference:{Branch:issue-13508629-1d7e-4c3b-a24e-8b2003a45c9d PR:1 SHA:7643e04a90f300b5a1141fe68d47bf53908ce449 URL:http://127.0.0.1:62722/acme/app/pulls/1}}] |
| decisions.jsonl 记下返工的推送（沿用开工的授权） | PASS |  |
| 主理与审查的会话都挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval（在 Alcove 里答的）和 PR 的 artifact | PASS | 2 个会话 [{ID:4d3311e1-4086-4f33-ac64-c93b432f6914 Kind:code-review IssueID:13508629-1d7e-4c3b-a24e-8b2003a45c9d Card:card-b77bd5ffee19} {ID:19868f7f-466e-48d6-9456-41e78b920179 Kind:code-owner IssueID:13508629-1d7e-4c3b-a24e-8b2003a45c9d Card:card-b77bd5ffee19}]；主理会话 11 条事件 |
| 抓包：主理与审查发到网关的请求只带网关令牌，没有组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码 | PASS | 执行者请求 4 个，令牌 1 种 |
| 组织工作区里的主理也拿到 pstack：/poteto-mode 带着 poteto-mode 的 SKILL.md 发到模型 | PASS | 带技能全文的请求 3 个 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
