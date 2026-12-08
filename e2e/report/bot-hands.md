# ADR 0012 B4：跨设备执行（设备事实、候选与硬条件、sandbox_open、三处告知、停止与换一台、掉线）

darwin/arm64 · 2026-12-08T17:35:00Z

复现：`go test -tags e2e ./e2e -run '^TestBotHands$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。三个隔离数据目录的 Alcove 实例经本机盲转发中继互连，每台一根可拔的“网线”；bot 的大脑是带 bots 能力的假插件，测试经真实的边车协议替它调用 devices.candidates、sandbox.open、card.task.start；B 上的 Codex 是登记为 codex 的假运行时进程。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 三台 Alcove 各自隔离数据目录，经本机中继配对：B、C 用 A 的配对码，另有一部只做控制端的手机 | PASS | A=4d26fafc B=bda74d53 C=84ce10eb |
| A 上装假的 bot 大脑（bots 能力）；bot「编码者」「周报」住在 A；密钥 github-token 只存在 A | PASS |  |
| 主人在 A 上建卡「修登录页」交给编码者，绑定 B 上的工作区；卡片经 onCardAssigned 到大脑 | PASS | card-33ecb9868443 |
| devices.candidates：设备事实经快照的 placement 报来；只有 B 合格，A 缺工作区、C 关了开关、手机只遥控 | PASS | 候选：设备B（工作区「登录页项目」在那台上，它插着电、现在空闲；沙盒 seatbelt、电源 ac、负载 0.34、空闲磁盘 9 GB）；排除：A「没装执行者 codex、卡片的工作区不在这台设备上」，C「「允许 bot 在这台设备上运行」关着、没装执行者 codex、卡片的工作区不在这台设备上」，手机「手机只遥控别的设备，不跑任务」 |
| sandbox.open 到 B：对话里一句话说明设备和理由 | PASS | 这件事我在『设备B』上做：工作区「登录页项目」在那台上，它插着电、现在空闲。要换就点「换一台」。 |
| 卡片上的设备标签：A 的看板和 B 经快照看到的都是「设备B」，点开有理由和全部候选 | PASS | 标签 设备B，候选 4 台 |
| B 上的横幅（带停止），B 不是住处所以还发了一条系统通知 | PASS | 「编码者」正在这台设备上做「修登录页」 · 通知：「编码者」在这台设备上干活：「编码者」正在这台设备上做「修登录页」（住处：设备A） |
| 在 B 的横幅上点停止：B 上的手立刻停下、横幅消失；A 上的卡片回「等你」 | PASS | 已停止（主人点了停止）：『设备B』上的 0 个执行者已退出，沙盒已关闭 |
| 卡片在 B 上起 Codex（card.task.start → remote.task.start），B 上有 Codex 进程在跑 | PASS | pid 97962 · {"workspaceId":"59eefd21eaad","sessionId":"bot-33ecb9868443-1-f1cd","runtimeId":"3c4391ec56f1e4d59fe2bcff","worktreePath":"/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1099552080/b/data/worktrees/bot-33ecb9868443-1-f1cd"} |
| 在 A 上点停止：B 上的 Codex 进程先退出，卡片才回「等你」 | PASS | 已停止（主人点了停止）：『设备B』上的 1 个执行者已退出，沙盒已关闭 |
| B 断网时点停止：卡片停在「停止中」（看板仍在进行中列），「换一台」不可用；B 上的 Codex 还在跑 | PASS | 停止中：『设备B』连不上，它一连上就先停下那里的执行者 · 换一台：jsonrpc -32602: 停止中：『设备B』还没确认停下，「换一台」不可用 |
| B 回来后先执行停止：B 上的 Codex 退出、沙盒关闭，卡片这才回「等你」 | PASS | 已停止（主人点了停止）：『设备B』上的 1 个执行者已退出，沙盒已关闭 |
| B 中途断网：卡片进「等你」，写明「『设备B』离线了」；这时也不能换一台 | PASS | 『设备B』离线了 · 换一台：jsonrpc -32602: 『设备B』离线，那里的执行者停不下来，「换一台」不可用 |
| B 回来：卡片的手重新连上，再点停止就停下 | PASS | 已停止（主人点了停止）：『设备B』上的 0 个执行者已退出，沙盒已关闭 |
| 不绑工作区的卡片：候选是 A 和 B；C（开关关着）和手机不在候选里，硬点 C 被宿主拒绝 | PASS | 候选 [设备A 设备B]；开到 C：sandbox.open: err -32602 『设备C』不符合硬条件：「允许 bot 在这台设备上运行」关着 |
| 换一台：先在 B 上停下（横幅消失、上一段运行记为 stopped），再按 bot 的选法开到 A，对话里说清楚改动留在原设备 | PASS | 已在『设备B』上停下，改在『设备A』上做：它插着电、现在空闲，这是它的住处。在『设备B』的 worktree 里做过的改动还留在那台上：要么从头来，要么等它回来再接着做。 |
| 密钥只在 A 上：「周报」的卡片候选只有 A，B 因缺密钥被排除、硬开到 B 被拒；在 A 的沙盒里密钥在环境变量里，输出只见 «secret:github-token» | PASS | B 排除理由「没有密钥「github-token」（密钥不离开所在的设备）」；exec {"exitCode":0,"stdout":"token=«secret:github-token»\n","stderr":"","duration":19757292} |
| 手机和关了开关的 C 在所有候选里都没出现过 | PASS |  |
| B 记下了每次手的调用（方法、botId、cardId） | PASS | 12 行 |
| 结束：三台实例关闭，所有 Codex 进程都已退出 | PASS | [97962 97978] |
