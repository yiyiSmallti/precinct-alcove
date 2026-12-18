# dsh：未安装 · 成员自己的 bot 接组织代码 Issue（组织策略开关）：开关与仓库决定谁接 → 阿桂的卡片 → 自己的执行者走组织网关、读得到自己的技能 → 推代次分支 → 开 PR → 关开关后返工照旧回到同一张卡片；不能改派、不能开子卡

darwin/arm64 · precinct-daily-0.1.0-alpha.44.tgz · precinct-cloister-0.1.0-alpha.23.tgz · 真实 Cloister（替身 Gitea）与 Gatehouse，模型与企微是假的 · 2026-12-18T09:52:01Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 网关起来：真实 Gatehouse（org 模式），前面一层记下设备发去的每个请求（抓包） | PASS | 127.0.0.1:50175 |
| Alcove 起来 | PASS |  |
| 装上 daily 与 cloister 两个插件（签名包），边车都在运行 | PASS |  |
| B 扫码加入、管理员批准；组织的日常 bot 以本机为主力 | PASS | 组织里的日常助手同一时间只在一处运行。云端：待命；B 的设备（本机）：主力。 |
| B 把 acme/app 的一份 clone 设为这个仓库的代码工作区：工作区归 cloister 插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1415323623/app |
| B 自建 bot 阿桂：bot.json 写着接 app* 仓库的组织代码 Issue，带一个自己的技能；组织策略的开关没开：Alcove 发给插件的 bot 列表里阿桂没有可接仓库，资料卡写着策略没开 | PASS | 列表里的可接仓库 []；资料卡 [app*]（开着：false） |
| 管理员在组织策略里打开 alcove_bots.member_bots_take_code_issues：策略同步到 B 的设备，Alcove 发给插件的列表里阿桂带上 app*，资料卡写着可接 | PASS | [app*] |
| A 建 acme/app 的代码类 Issue 派给 B：组织的 Index 的执行者里有 bot:agui（接 app*），方案写明执行者是阿桂，面板上待确认，连廊上方案待审核、Issue 为 awaiting | PASS | Issue a8d96d7b-6ecd-4beb-9795-099b817500be；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["app*"]}]}；方案 "执行者：阿桂（bot:agui，接仓库 app* 的代码 Issue）" |
| B 点开工：卡片在 B 自己的看板上、交给阿桂（来自组织的 Index），放在 acme/app 的工作区；组织的看板上没有这个 Issue 的卡片 | PASS | card-5743f319cedd agui 8b0c85f3579d queued |
| 阿桂的这张卡片不能改派、不能开子卡；Alcove 也不给阿桂建它不接的仓库（acme/other）的卡片 | PASS | 改派给帮手：jsonrpc -32602: 组织 Issue 的卡片不能改派：由接下它的 bot 自己做完；开子卡给帮手：jsonrpc -32602: 组织 Issue 的卡片不能再派子卡片：由接下它的 bot 用自己的执行者做完；给阿桂建 acme/other 的组织 Issue 卡片：jsonrpc -32602: 组织 Issue 的卡片要交给编码（组织），或交给组织策略允许接代码 Issue、并声明接 acme/other 的成员自己的 bot |
| 阿桂的执行者的简报带着阿桂的设定和技能清单；在组织工作区的 worktree 里、bot 沙盒下读得到技能的副本（bot-skills/agui），读阿桂自己文件夹里的原件被沙盒挡住 | PASS | 带技能的简报 1 份；读副本 1 次，第一次："1: ---\n2: name: app-dev\n3: description: acme 应用的写法\n4: ---\n5: 改 acme 应用先读这里。AGUI-SKILL-18f250510fb17798\n6: "；读原件 1 次，第一次："EPERM: operation not permitted, open '/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1415323623/data/bots/agui/skills/app-dev/SKILL.md'" |
| 阿桂的执行者计划 → 实现 → 审查通过后推到 issue-a8d96d7b-6ecd-4beb-9795-099b817500be：cloister 插件用 B 本机的 git 推，收下的推送认证身份都是 B（bob） | PASS | head 4eaef19ac318973edcbeaedb912df38e9a4cc90a；GET /acme/app.git/info/refs?service=git-receive-pack 401 user=""；GET /acme/app.git/info/refs?service=git-receive-pack 200 user="bob"；POST /acme/app.git/git-receive-pack 200 user="bob" |
| 抓包：阿桂的执行者发到模型的请求都经组织网关、只带网关令牌；没有 B 自己的模型密钥、组织令牌（JWT）、插件的 refresh token 和 B 的 git 密码，模型那头也没收到带 B 密钥的执行者请求 | PASS | 执行者请求 7 个，令牌 1 种 |
| 组织的 Index 的 Ticket 收到交付：面板上是 issue-a8d96d7b-6ecd-4beb-9795-099b817500be 的 compare 页；decisions.jsonl 记下这次推送 | PASS | http://127.0.0.1:50178/acme/app/compare/main...issue-a8d96d7b-6ecd-4beb-9795-099b817500be |
| B 在 compare 页开 PR：按分支认领，第 1 轮交付单，Issue 进入评审 | PASS | PR #1 http://127.0.0.1:50178/acme/app/pulls/1 |
| 组织关掉开关：列表里阿桂不再带可接仓库，Alcove 不再给阿桂建组织 Issue 卡片；正在等评审的那张卡片照旧 | PASS | 卡片 card-5743f319cedd waiting |
| 开关已关，A 在 PR 上要求修改：同一 Ticket、阿桂的同一张卡片返工，快进推到同一分支，第 2 轮交付单 | PASS | ticket 64664135d5fa77a8604732e463943c2d；head 4eaef19ac318973edcbeaedb912df38e9a4cc90a → acedca3eff83384ede3b06b04460bf97f3f839df |
| 阿桂的主理与审查会话挂在这个 Issue 上进了会话仓库（code-owner、code-review），主理会话里有两次推送的 approval 和 PR 的 artifact | PASS | 2 个会话 [{ID:f8007782-1a5b-4696-8529-65dfe814f9e7 Kind:code-review IssueID:a8d96d7b-6ecd-4beb-9795-099b817500be Card:card-5743f319cedd} {ID:3a9e9960-3325-4318-96a0-f0a7e4679e2d Kind:code-owner IssueID:a8d96d7b-6ecd-4beb-9795-099b817500be Card:card-5743f319cedd}]；主理会话 13 条事件 |
| 开关关着，A 再派一个 acme/app 的代码 Issue：组织的 Index 的执行者里没有阿桂，开工后卡片照旧交给编码（组织） | PASS | Issue cf898434-315c-4aad-9c9d-61efb25e7d6e；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"}]} |
| 开关打开、阿桂改成只接 gxqt*：执行者里的阿桂带着 gxqt*，acme/app 的 Issue 不归它，开工后交给编码（组织） | PASS | Issue 51f0cc32-e5ec-4cd9-9c38-e839d5d2d5fa；执行者 {"executors":[{"id":"index","label":"Index","kind":"index"},{"id":"codex","label":"Codex","kind":"codex","mode":"managed"},{"id":"cloud-sandbox","label":"云沙盒","kind":"cloud-sandbox"},{"id":"code","label":"编码（组织）","kind":"bot"},{"id":"bot:agui","label":"阿桂","kind":"bot","repos":["gxqt*"]}]} |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
