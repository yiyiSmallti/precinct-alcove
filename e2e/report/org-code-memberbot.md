# dsh：未安装 · 成员自己的 bot 接组织代码 Issue（组织策略开关）：开关与仓库决定谁接 → 阿桂的卡片 → 自己的执行者走组织网关、读得到自己的技能 → 推代次分支 → 开 PR → 关开关后返工照旧回到同一张卡片；不能改派、不能开子卡

darwin/arm64 · precinct-daily-0.1.0-alpha.44.tgz · precinct-cloister-0.1.0-alpha.23.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-18T10:03:25Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:63774 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 改用我已有的 Gitea 账号 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae4214461828/app |
| B 自建 bot 阿桂：bot.json 写着接 app* 仓库的组织代码 Issue，带一个自己的技能；组织策略的开关没开：Alcove 发给插件的 bot 列表里阿桂没有可接仓库，资料卡写着策略没开 | PASS | 列表里的可接仓库 []；资料卡 [app*]（开着：false） |
| 管理员在组织策略里打开 alcove_bots.member_bots_take_code_issues：策略同步到 B 的设备，Alcove 发给插件的列表里阿桂带上 app*，资料卡写着可接 | PASS | [app*] |
| A 建 acme/app 的代码类 Issue 派给 B：组织的 Index 的执行者里有 bot:agui（接 app*），方案写明执行者是阿桂，面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue 46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["app*"]}]}；方案 "执行者：阿桂（bot:agui，接仓库 app* 的代码 Issue）" |
| B 点开工：卡片在 B 自己的看板上、交给阿桂（来自组织的 Index），放在 acme/app 的工作区；组织的看板上没有这个 Issue 的卡片 | PASS | card-db35eee8633e agui b13eb7edcf4e queued |
| 阿桂的这张卡片不能改派、不能开子卡；Alcove 也不给阿桂建它不接的仓库（acme/other）的卡片 | PASS | 改派给帮手：jsonrpc -32602: 组织 Issue 的卡片不能改派：由接下它的 bot 自己做完；开子卡给帮手：jsonrpc -32602: 组织 Issue 的卡片不能再派子卡片：由接下它的 bot 用自己的执行者做完；给阿桂建 acme/other 的组织 Issue 卡片：jsonrpc -32602: 组织 Issue 的卡片要交给编码（组织），或交给组织策略允许接代码 Issue、并声明接 acme/other 的成员自己的 bot |
| 阿桂的执行者的简报带着阿桂的设定和技能清单；在组织工作区的 worktree 里、bot 沙盒下读得到技能的副本（bot-skills/agui），读阿桂自己文件夹里的原件被沙盒挡住 | PASS | 带技能的简报 1 份；读副本 1 次，第一次："1: ---\n2: name: app-dev\n3: description: acme 应用的写法\n4: ---\n5: 改 acme 应用先读这里。AGUI-SKILL-18f250f0b3ea92c8\n6: "；读原件 1 次，第一次："EPERM: operation not permitted, open '/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae4214461828/data/bots/agui/skills/app-dev/SKILL.md'" |
| 阿桂的执行者计划 → 实现 → 审查通过后推到 issue-46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba：cloister 插件用 B 的 Gitea 令牌推，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head 3c904d6ae7fe56d24bb476917e5d590b19b309ea；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| 抓包：阿桂的执行者发到模型的请求都经组织网关、只带网关令牌；没有 B 自己的模型密钥、组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌，模型那头也没收到带 B 密钥的执行者请求 | PASS | 执行者请求 7 个，令牌 1 种 |
| 组织的 Index 的 Ticket 收到交付：面板上是 issue-46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba 的 compare 页；decisions.jsonl 记下这次推送 | PASS | http://127.0.0.1:63777/acme/app/compare/main...issue-46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba |
| B 在 compare 页开 PR：按分支认领，第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:63777/acme/app/pulls/1 |
| 组织关掉开关：列表里阿桂不再带可接仓库，Alcove 不再给阿桂建组织 Issue 卡片；正在等评审的那张卡片照旧 | PASS | 卡片 card-db35eee8633e waiting |
| 开关已关，A 在 PR 上要求修改：同一 Ticket、阿桂的同一张卡片返工，快进推到同一分支，第 2 轮交付单 | PASS | ticket 1b862454a899c7236d1c6f53887ca96d；head 3c904d6ae7fe56d24bb476917e5d590b19b309ea → b964affd66bdcf1d72d2d9b2406d5440eb4fa531 |
| 阿桂的主理与审查会话挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval 和 PR 的 artifact | PASS | 2 个会话 [{ID:23ecced1-7931-4e59-8647-8b9f090b746e Kind:code-review IssueID:46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba Card:card-db35eee8633e} {ID:322cc4cd-1ebd-4de2-8e05-e72463eebed5 Kind:code-owner IssueID:46bbc45a-ac8b-42c7-b26e-0b5dcfb891ba Card:card-db35eee8633e}]；主理会话 13 条事件 |
| 开关关着，A 再派一个 acme/app 的代码 Issue：组织的 Index 的执行者里没有阿桂，开工后卡片照旧交给编码（组织） | PASS | Issue 41ead482-12fa-4cea-99a1-99df2472842a；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"}]} |
| 开关打开、阿桂改成只接 gxqt*：执行者里的阿桂带着 gxqt*，acme/app 的 Issue 不归它，开工后交给编码（组织） | PASS | Issue 62eb9cd9-e2e7-4ff0-8561-dfc6fd37fa11；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["gxqt*"]}]} |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
