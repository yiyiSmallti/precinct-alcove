# ADR 0010 I1：Index 身份合一 e2e

本机 darwin/arm64，2026-12-07。Alcove 分支 feat/index-identity-i1，daily 插件取 precinct-dovetail 同名分支构建的 precinct-daily-0.1.0-alpha.30。命令（重任务串行、dsh 不在 PATH）：

```bash
ALCOVE_E2E_INDEX_BIN=resources/darwin-arm64/runtime/index/bin.js ALCOVE_RUNTIME_MODULES=resources/darwin-arm64/runtime/node_modules ALCOVE_E2E_NODE=<node 绝对路径> DOVETAIL_DIR=../precinct-dovetail ALCOVE_E2E_DOVETAIL=/nonexistent go test -p 2 -tags e2e ./e2e/ -count=1
```

全量 e2e 通过（市场、组织链路、移动端、受管理 CLI、IM 集成因本机没有对应环境跳过）。审查修复后重跑了下面四份。e2e/report/ 在 .gitignore 里，这里存一份副本。

## dsh：未安装 · Index 身份合一（ADR 0010 I1）：改名、SOUL 迁移、侧栏、主会话的 SOUL 与「关于我」e2e

darwin/arm64 · 2026-12-07T19:29:38Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 升级：数据目录里有改过的 bot/SOUL.md（带学到的说话方式）和人设页字段（名字小砚、称呼老王、语气亲切），Alcove 的 SOUL 是默认版；装上新版 daily 并握手 | PASS |  |
| 改过的 bot/SOUL.md 整份成了 Alcove 的 SOUL：名字小砚写进 frontmatter，称呼、语气接在「说话方式」末尾，学到的说话方式并进「学到的说话习惯」 | PASS |  |
| 迁移完：边车状态里的人设字段清掉，bot/SOUL.md 改名为 SOUL.md.migrated（不删） | PASS |  |
| 侧栏「助手」下是 SOUL 的名字「小砚」（alcove.assistant 的插件，Index 的头像），不再显示「日常助手」；插件页的名字是「Index 助手」；开场白「你好，我是 小砚」 | PASS | 侧栏渲染文本含「助手 / 小砚」，无「日常助手」 |
| 个人 bot 主会话发给模型的请求：## Persona 下是 Alcove 的 SOUL（小砚的正文与称呼），底线紧随其后；运行时上下文里有「关于我」 | PASS |  |
| 组织 bot（经 org link 投一条组织消息）的请求里只有默认 SOUL 加名字「小砚」和组织那条底线，没有用户改写的正文，也没有「关于我」 | PASS |  |
| 两边都改过：同样的旧人设，Alcove 的 SOUL 也改写过（名字阿砚）；装上新版 daily | PASS |  |
| 不自动合并：Index 对话里出一张选择卡，并排显示两份的开头（用设置里的 SOUL / 用原来的人设），点之前两份都不动 | PASS |  |
| 选「用原来的人设」：SOUL 换成旧人设，原来的 Alcove SOUL 存成 personal/SOUL.from-daily.md 备查，卡片收起按钮，bot/SOUL.md 改名 | PASS |  |
| 没改过：bot/SOUL.md 是旧的内置默认人设原文，人设页只有自动带的名字 Mason；装上新版 daily | PASS |  |
| 什么都不搬：Alcove 的 SOUL 仍是默认版（名字 Index），bot/SOUL.md 改名为 SOUL.md.migrated | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |

## dsh：未安装 · 日常助手：待办、提醒卡片与稍后提醒、SOUL、技能、联网工具、飞书通道 e2e

darwin/arm64 · 2026-12-07T19:29:00Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 安装 daily 并握手 | PASS |  |
| 握手时登记「待办」「技能」「消息通道」三页，没有「人设与风格」页 | PASS |  |
| 新 bot 不再写 bot/SOUL.md，开场标题取 SOUL 的名字「你好，我是 Index」 | PASS |  |
| 在设置的 SOUL 里改名字为「小日」，开场标题随之改成「你好，我是 小日」 | PASS |  |
| 在「技能」页新建技能：写成 bot 工作区 .dsh/skills/weekly-report/SKILL.md 并列在页上 | PASS |  |
| 首个回合：模型请求里有 Alcove 的 SOUL（名字小日）加底线、新技能 weekly-report 和联网工具 | PASS |  |
| 引擎在跑时改 SOUL（persona.set），下一个回合就用新名字「小月」和新加的口头禅 | PASS |  |
| SOUL 恢复默认：下一个回合的提示词换回默认 SOUL（名字 Index） | PASS |  |
| 对话里加的待办出现在「待办」页（todo_add → todo.sync） | PASS |  |
| 在页上添加「买牛奶」并点完成：页面立即更新，引擎接下后同步也没有冲掉 | PASS | done:todo-78b8a4e2e2dee70778beaecd |
| 再问待办：模型的 todo_list 只剩「周五前交报销单」（页上的完成已到引擎） | PASS |  |
| 在「消息通道」页启用飞书：lark-cli 检查通过、事件连接就绪，页上显示 6 位绑定码 | PASS | 页上填的 lark-cli 路径优先于已安装的受管 CLI · 绑定码 762050 |
| 没发绑定码的消息被忽略；发了绑定码的人绑定成功，并在飞书里收到确认 | PASS |  |
| 绑定的人在飞书私聊：助手回到飞书原消息下；别人的私聊不进助手 | PASS |  |
| 到点的提醒是带「完成 / 10 分钟后 / 1 小时后 / 明天早上」的卡片，同时发到飞书 | PASS | schedule-sch-9aca4762-74a8-4ba6-881d-d3d9cda4b417@2026-12-07T19:29:30Z：done,snooze:10m,snooze:1h,snooze:tomorrow |
| 点「10 分钟后」：卡片收起按钮写明稍后提醒的时间，「提醒与日程」页列出它，可以取消 | PASS | unsnooze:71ec8196962455dba5baa195 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |

## dsh：未安装 · 日常助手：从个人工作区学习用户并结晶（画像、人设、定时任务、技能）e2e

darwin/arm64 · 2026-12-07T19:28:25Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 安装 daily（声明 personal_context、personal_history）并握手；「记忆」页有「学习你的习惯」，两个开关默认打开 | PASS |  |
| 没和助手聊过天，只在个人工作区里干过活：安静一段时间后照样整理，交给引擎的是这两段对话（旧的在前），插件跑的任务不在里面；没选工具模型时整理用主模型 | PASS | 安静 9s 后开始，整理用的模型 deepseek-v4-flash |
| 学到的两条工作偏好立即生效：「记忆」页列为「关于我」条目，个人上下文的 AGENTS.md 里有这两条，用户自己原来写的内容还在；对话里不出消息；同一条删两次的 profile_note 被拒、什么也没写 | PASS | # 我的约定
- USER-OWN-RULE 提交信息用英文

<!-- alcove-daily:learned 日常助手学到的工作偏好，在助手的「记忆」页管理 -->
- 回答先给结论，再说细节
- 代码注释用英文
<!-- /alcove-daily:learned -->
 |
| 在「记忆」页删掉一条：AGENTS.md 里随即没有它、引擎也收到了，页面上留「恢复」；点恢复后又回到 AGENTS.md | PASS | # 我的约定
- USER-OWN-RULE 提交信息用英文

<!-- alcove-daily:learned 日常助手学到的工作偏好，在助手的「记忆」页管理 -->
- 回答先给结论，再说细节
<!-- /alcove-daily:learned -->
 |
| 说话方式建议卡片（收下 / 不要）：收下前 SOUL 不变，收下后加进 Alcove SOUL 的「学到的说话习惯」 | PASS |  |
| 定时任务建议：收下前没有日程；在「记忆」页收下后，「提醒与日程」页出现每天重复的「到点让我处理」任务，可以取消 | PASS |  |
| 从个人工作区学到的技能：收下后助手自己有，个人上下文的 skills/release-notes 里也有，个人工作区都能用 | PASS |  |
| 在「技能」页删掉学到的技能：助手自己的和个人上下文里的副本都删掉，别的个人技能不动 | PASS |  |
| 整个过程中引擎的学习工具没有报错 | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |

## dsh：未安装 · 日常助手：开场、提醒与记忆管理、每日简报、在工作区里干活 e2e

darwin/arm64 · 2026-12-07T19:28:36Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 安装 daily 并握手 | PASS |  |
| 握手时登记开场（inbox_intro，带示例）和「提醒与日程」「记忆」两页 | PASS |  |
| 对话里记下的记忆出现在「记忆」页（memory.sync） | PASS |  |
| 对话里定的提醒出现在「提醒与日程」页 | PASS | 下次 明天 19:00 · 提醒 |
| 在页上删除记忆、取消提醒，页面立即更新 | PASS | forget:mem-0dc4c17f-8569-482b-af41-f8d202e21b63 · cancel:sch-aea87a73-f3d4-4f6a-b74c-300717cb98f2 |
| 引擎收到删除：再问时记忆里已没有「美式」，同步后提醒也没有回来 | PASS |  |
| 打开每日简报（定在下一分钟），到点在对话里收到简报 | PASS | 时间 11:29 |
| 接下需要工作区的事：Alcove 先问用户在哪个工作区做（task.start） | PASS | 标题：整理 README 待办；说明：起因：帮我把项目 README 里的待办整理成清单 |
| 用户选了「演示项目」：任务在该工作区作为助手的会话运行，对话里告知已开始 | PASS | task-0f8b1e14-27268e0b45fa4375a3e13c6ff8a2e199 |
| 任务的汇报交回引擎，助手在对话里告诉用户结果 | PASS |  |
| 授权只限这一个会话：同一工作区的其他会话不让插件用 | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |
