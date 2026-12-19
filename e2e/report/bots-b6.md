# ADR 0012 B6：导出导入、组织下发、编码 bot 作为联系人（卡片在仓库所在设备上开 worktree）、编码的组织实例

darwin/arm64 · 2026-12-19T13:36:53Z

复现：`go test -tags e2e ./e2e -run '^TestBotsB6$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。甲、乙是两个隔离数据目录的 Alcove 实例，各装一份打好的 @precinct/daily 做 bot 的大脑，经本机盲转发中继配对；模型是脚本化的假模型；乙上的 Codex 是登记为 codex 的假运行时进程，按提示词回固定的阶段报告；仓库的远端是本机裸仓库。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 甲、乙各自隔离数据目录，各装 daily 做 bot 的大脑；甲住着「周报」（自建，甲上勾过外发飞书 auto 和网络 *）和「编码」（主人改过 SOUL） | PASS | 甲=e2351a73 乙=6d831f02 |
| 甲上「周报」记下一条记忆（暗号），再问时从记忆里答出 | PASS |  |
| 甲导出「周报」：文件名是 <名字>.alcovebot，压缩包里只有定义、SOUL 和试跑用例，没有 memory/、home/、住处和记忆内容 | PASS | 周报.alcovebot：bot.json、SOUL.md、examples/hello.md |
| 乙导入：同一张「添加联系人」确认页，来源「导入」，外发 auto 和网络 * 是逐个勾选的框、缺省都不勾，检查全过 | PASS | 来源 imported · 来自 周报.alcovebot · network:*=false，send:lark=false |
| 乙上确认（什么都不勾）：住处是乙、来源「导入」，外发飞书回到「每次确认」，网络只剩 api.github.com，记忆和 home/ 都是空的 | PASS | send map[lark:confirm] · network [api.github.com] |
| 乙上的「周报」可用：在乙的联系人里（来源导入），回「你好」；问暗号答不知道（甲的记忆没带过来） | PASS |  |
| 乙的组织策略 alcove_bots.enabled: false：导入的「周报」还在联系人里、标「停用」，发消息被拒并说明原因，也不再交给大脑运行 | PASS | 状态 disabled · 组织策略停用了主人自建和导入的 bot（alcove_bots.enabled: false） |
| 乙的组织策略改成 alcove_bots.import: deny：再导入同一个文件被拒 | PASS |  |
| 乙经中继和甲配对，打开「允许 bot 在这台设备上运行」；乙上有工作区「登录页」（git，远端是裸仓库，origin/main 比本地 HEAD 多一个别人的提交）和 Codex | PASS | origin/main 1de00eb6，本地 HEAD a01a86b5 |
| 甲上建卡「登录页：空密码要提示」交给「编码」，绑定乙上的工作区；「编码」（主人改过的 SOUL 加底线）用 code_task 开工，卡片进「等你」带着计划 | PASS | card-018a49d02419 · 计划等你开工：阶段：计划 |
| 在仓库所在的乙上做，并三处告知：「编码」对话里一句话说设备和理由、卡片设备标签「设备乙」、乙上有横幅 | PASS | 这件事我在『设备乙』上做：工作区「登录页」在那台上，它插着电、现在空闲。要换就点「换一台」。 |
| worktree 开在乙的数据目录里，基线是 origin/main（不是乙的本地 HEAD）；计划的说明在乙的 Codex 里跑，回报经 remote.hand.idle 回到甲的引擎 | PASS | hand-e2351a739d6b66a0e998b405f23ed95e-code--code-c77a7783 @ 1de00eb6 |
| 在乙上点「编码」对话里的「开工」：乙上的那份对话里有开工卡，点击经 remote.bot.action 送到住处甲 | PASS | codegate:code-c77a7783:5 |
| 实现那一轮在乙上结束时甲断网：这一轮的回报存进乙的 board/hand-idle.json、反复重试，没有丢 | PASS | 等着送的回报 1 条 |
| 甲回来：乙送出存着的回报，编码任务接着走；实现与自检通过后直接在乙上提交（没有独立审查，乙的 Codex 只跑了主理的计划和实现），乙用自己的 git 凭据把分支推到远端（没装 GitHub 插件，只推分支）；远端 main 没动；乙上没有剩下没送的回报 | PASS | feat/login-empty-password = 993d5446；乙的 Codex：计划→实现与自检 |
| 甲加入组织：策略下发两个 bot，用组织密钥签名的「站会」出确认页（来源「组织」），签名对不上的「冒名」不出现；确认后联系人里来源「组织」，文件夹在 bot-org/bots/ 下，交给大脑时标 org | PASS | 组织 · /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae3278720524/a/data/bot-org/bots/standup |
| 主人自己的「编码」记下一条记忆（暗号） | PASS |  |
| 组织 Index 把代码类 Issue 派给编码的组织实例：请求里是第一方默认 SOUL 加底线、没有主人改的 SOUL；它查暗号查不到主人「编码」的记忆 | PASS | 我不知道暗号。 |
| 看板上这张卡片的负责人是「编码（组织）」、只读；联系人里没有它；卡片存在 bot-org/ 下而不是主人的看板文件里 | PASS | Mason（组织） |
| 丙、丁都用主人的同一账号（假 GitHub 身份）与甲配对、完全控制；丙在组织里、有 Cloister 签给它的成员声明，丁不在组织里；乙只用配对码配对 | PASS | 丙=6bda8513 丁=d37ab517 |
| 跨设备：同一成员、同一组织、声明验过的丙上，联系人里有甲上的「站会」（来源组织），在丙上发「你好」、回复回到丙，对话存在丙的 bot-org/ 下；看板上也有那张「编码（组织）」的只读卡片 | PASS | 站会 @ 设备甲 · Mason（组织） |
| 只配对、自称同一组织 id 的乙：快照里没有组织的 bot 和卡片，联系人和看板里都没有，直接发 remote.bot.send 给「站会」被拒，也收不到「站会」的对话行；拿组织卡片的 id 调 remote.card.create 也拿不到卡片 | PASS | jsonrpc -32602: 组织的 bot 只和同一个组织的设备往来 · jsonrpc -32602: 组织的 bot 只接同一个组织的设备上主人派的卡 |
| 同账号、完全控制但不在组织里的丁（没有成员声明）：甲给它的快照里没有组织的 bot、卡片和声明，联系人、看板里都没有；直接发给「站会」、拿组织卡片的 id 调 remote.card.create 都被拒；丁连着甲时丙又和「站会」说了一轮，甲一条对话行也没推给丁（不再是推过去再丢）；只用配对码配对的乙收到甲的请求里一份声明也没有 | PASS | 推给丁的组织对话行 0 条 · 甲拿到声明后发给乙的请求 7 个、带声明 0 个 · jsonrpc -32602: 组织的 bot 只和同一个组织的设备往来 |
| 伪造、过期、别的组织或成员、拿别台设备的声明都被拒：丙经自己的连接出示这些声明，快照里都没有组织的 bot，发消息和拿组织卡片都被拒；同一连接出示丙自己的真声明就有；只配对的乙拿丙的真声明也拿不到 | PASS | 别的密钥签的、过期的、还没到签发时间的、别的组织的、同组织别的成员的、甲自己的声明被丙拿来用、改了有效期没重签的、不是声明的乱码 |
| 丙上给甲的「站会」派卡时甲离线：卡片排队在丙的 bot-org/ 下（看板文件和待发队列都不在主人的那份里）；组织撤了「站会」，甲回来后拒收，卡片在丙的组织存储里标失败；只配对的乙拿丙的快照（自称同组织）也没有这张卡片和它的正文，看板上也没有 | PASS | failed · 设备拒收：jsonrpc -32602: bot "org:standup" 不在这台设备上 |
| 编码卡片的手已开在乙上（计划等你开工）时甲的策略改成 alcove_bots.devices: own：点「开工」后不再在乙上跑实现那一轮，乙上那只手和执行者都停下，「编码」说明原因；编码任务进「等你」带着原因，引擎不再重试 task.input（15 秒内乙上 Codex 的轮数和这个会话收到的 task.input 都不再增长） | FAIL | waiting ·  · task.input 0→0 condition not met in time: card waiting question "" note "已停止（组织策略只允许在本人同账号的设备上跑 bot（alcove_bots.devices: own））：『设备乙』上的 1 个执行者已退出，沙盒已关闭" |
| 甲的组织策略 alcove_bots.devices: own：只配对、不同账号的乙不再是候选，绑定乙上工作区的编码卡片不开手，「编码」说明原因 | PASS | 编码任务「登录页加空密码校验」· 受理 |
| 乙自己的组织策略也是 alcove_bots.devices: own：只配对的甲直接发来的 remote.task.start 和 remote.task.input 都被乙拒收 | PASS | jsonrpc -32602: 组织策略只允许在本人同账号的设备上跑 bot（alcove_bots.devices: own） |
| 结束：两台实例关闭，乙上的 Codex 进程都已退出 | PASS | [13923] |
