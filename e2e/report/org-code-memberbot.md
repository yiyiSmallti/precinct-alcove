# dsh：未安装 · 成员自己的 bot 接组织代码 Issue（组织策略开关）：开关与仓库决定谁接 → 阿桂的卡片 → 自己的执行者走组织网关、读得到自己的技能 → 推代次分支 → 开 PR → 关开关后返工照旧回到同一张卡片；不能改派、不能开子卡

darwin/arm64 · precinct-daily-0.1.0-alpha.60.tgz · precinct-cloister-0.1.0-alpha.29.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-20T14:09:29Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:51148 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 在设置页点「帮我开一个」：access 在 Gitea 里开了 B 的账号、给本机一个令牌（forge-credential），有人在 Gitea 里给这个账号 acme/app 的写权限 | PASS | 已加入组织（张三），本设备「B 的设备」已获组织管理员批准，已连接。Gitea 账号：zhangsan。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae765181023/app |
| B 自建 bot 阿桂：bot.json 写着接 app* 仓库的组织代码 Issue，带一个自己的技能；组织策略的开关没开：Alcove 发给插件的 bot 列表里阿桂没有可接仓库，资料卡写着策略没开 | PASS | 列表里的可接仓库 []；资料卡 [app*]（开着：false） |
| 管理员在组织策略里打开 alcove_bots.member_bots_take_code_issues：策略同步到 B 的设备，Alcove 发给插件的列表里阿桂带上 app*，资料卡写着可接 | PASS | [app*] |
| A 建 acme/app 的代码类 Issue 派给 B：组织的 Index 的执行者里有 bot:agui（接 app*），方案写明执行者是阿桂，面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue 9ae57637-d131-4045-918e-19c95de685b3；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["app*"]}]}；方案 "执行者：阿桂（bot:agui，接仓库 app* 的代码 Issue）" |
| 没人点开工：B 的主 Bot 审过方案代 B 开工（审的时候和开工后都不算等 B，B 收不到「等你确认开工」）；卡片在 B 自己的看板上、交给阿桂（来自组织的 Index），放在 acme/app 的工作区；组织的看板上没有这个 Issue 的卡片 | PASS | card-b4e3f116d32f agui 28179995fa12 queued |
| 阿桂的这张卡片不能改派、不能开子卡；Alcove 也不给阿桂建它不接的仓库（acme/other）的卡片 | PASS | 改派给帮手：jsonrpc -32602: 组织 Issue 的卡片不能改派：由接下它的 bot 自己做完；开子卡给帮手：jsonrpc -32602: 组织 Issue 的卡片不能再派子卡片：由接下它的 bot 用自己的执行者做完；给阿桂建 acme/other 的组织 Issue 卡片：jsonrpc -32602: 组织 Issue 的卡片要交给编码（组织），或交给组织策略允许接代码 Issue、并声明接 acme/other 的成员自己的 bot |
| 阿桂的执行者的简报带着阿桂的设定和技能清单；在组织工作区的 worktree 里、bot 沙盒下读得到技能的副本（bot-skills/agui），读阿桂自己文件夹里的原件被沙盒挡住 | PASS | 带技能的简报 1 份；读副本 1 次，第一次："1: ---\n2: name: app-dev\n3: description: acme 应用的写法\n4: ---\n5: 改 acme 应用先读这里。AGUI-SKILL-18f2fb81640125d8\n6: "；读原件 1 次，第一次："EPERM: operation not permitted, open '/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae765181023/data/bots/agui/skills/app-dev/SKILL.md'" |
| 阿桂的执行者计划 → 实现与自检通过后直接推到 issue-9ae57637-d131-4045-918e-19c95de685b3（推之前只收到计划和实现两份简报，没有独立审查，编码任务只有主理一个执行者）：cloister 插件用 B 的 Gitea 令牌推，收下的推送认证身份都是 B 的账号、带的是令牌 | PASS | head a6b398f41205f35168d75f673c0840e5f631a13b；简报 计划→实现与自检；执行者 [task-0814d12c-code-e1bb8a79-owner]；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="zhangsan" by=token；POST /acme/app.git/git-receive-pack 200 user="zhangsan" by=token |
| 抓包：阿桂的执行者发到模型的请求都经组织网关、只带网关令牌；没有 B 自己的模型密钥、组织令牌（JWT）、插件的 refresh token 和 B 的 Gitea 令牌，模型那头也没收到带 B 密钥的执行者请求 | PASS | 执行者请求 4 个，令牌 1 种 |
| cloister 插件推完就用 B 的 Gitea 令牌开了 PR（作者是 B、进 main、只有这一个，PR 接口只收到 B 的一次 POST）；组织的 Index 的 Ticket 收到交付：面板上就是这个 PR；decisions.jsonl 记下这次推送；阿桂的卡片等组织评审：在进行中、不算等 B，B 收不到「等你做个决定」 | PASS | PR #1 http://127.0.0.1:51150/acme/app/pulls/1（作者 zhangsan）；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token；卡片 waiting review=true |
| 连廊按分支认领插件开的 PR：第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:51150/acme/app/pulls/1 |
| 系统通知 · 接单：只弹一条，由阿桂发 | PASS | 1 条：[阿桂 · MEMBOT1 让 Greet 说你好] 阿桂接到组织的新 Issue |
| 系统通知 · PR 开好：只弹一条，由阿桂发 | PASS | 1 条：[阿桂 · MEMBOT1 让 Greet 说你好] 「MEMBOT1 让 Greet 说你好」做好了，已开 PR：http://127.0.0.1:51150/acme/app/pulls/1，等组织评审。 |
| 组织关掉开关：列表里阿桂不再带可接仓库，Alcove 不再给阿桂建组织 Issue 卡片；正在等评审的那张卡片照旧 | PASS | 卡片 card-b4e3f116d32f waiting |
| 开关已关，A 在 PR 上要求修改：同一 Ticket、阿桂的同一张卡片返工，快进推到同一分支，第 2 轮交付单；沿用同一个 PR，PR 接口仍只收到那一次 POST | PASS | ticket 1094b22e6bd94739df36adfd4b409c16；head a6b398f41205f35168d75f673c0840e5f631a13b → 0dba517054faad9b53adeabdcdabc7c8903ed0c7；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token；POST /api/v1/repos/acme/app/pulls 201 user="zhangsan" by=token；GET /api/v1/repos/acme/app/pulls?state=open&limit=50&page=1 200 user="zhangsan" by=token |
| 系统通知 · 需要修改、再推送：各弹一条，由阿桂发 | PASS | 2 条：[阿桂 · MEMBOT1 让 Greet 说你好] 「MEMBOT1 让 Greet 说你好」收到修改意见，我接着改。；[阿桂 · MEMBOT1 让 Greet 说你好] 「MEMBOT1 让 Greet 说你好」改好了，已更新交付：http://127.0.0.1:51150/acme/app/pulls/1，等组织再评审。 |
| 阿桂的主理会话挂在这个 Issue 上进了会话仓库（code-owner；没有 code-review，编码任务不再有独立审查），里面有两次推送的 approval 和 PR 的 artifact | PASS | 1 个会话 [{ID:d4b9b067-ad90-4340-9eeb-3b7548489adc Kind:code-owner IssueID:9ae57637-d131-4045-918e-19c95de685b3 Card:card-b4e3f116d32f}]；主理会话 14 条事件 |
| 开关关着，A 再派一个 acme/app 的代码 Issue：组织的 Index 的执行者里没有阿桂，开工后卡片照旧交给编码（组织） | PASS | Issue 52bf8a2d-b1e8-4a54-86e6-80f49d9ee3c9；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"}]} |
| 开关打开、阿桂改成只接 gxqt*：执行者里的阿桂带着 gxqt*，acme/app 的 Issue 不归它，开工后交给编码（组织） | PASS | Issue 7560a50e-7b50-47a1-9298-92eed69929a8；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["gxqt*"]}]} |
| 系统通知 · 之后几分钟没有再补弹这个 Issue 的 | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
