# 手机端远程操作

iOS 与 Android 在现有加密连接上使用这些 JSON-RPC 方法。方法名区分大小写，空参数用 {}。所有项目操作都传 workspaceId，宿主只解析已登记的个人项目。只读设备可调用下表标记为「读」的方法。其余操作需要完全控制，宿主拒绝其他身份。修改成功默认返回 `{"ok":true}`，失败返回 RPC 错误，不能以空列表代替错误。

## 通讯录头像

iOS 和 Android 在前台调用 `remote.snapshot` 时随请求传 `avatarTags`。首次传空对象，之后传当前电脑上已缓存的助手 ID 和图片标识。省略这个参数时，电脑不传图片。返回的 `bots` 里，当前电脑的本地助手有上传头像时带 `avatarTag`。图片有变化时再带 `avatarPNG`，内容为 96 × 96 的 PNG，经 Base64 编码。每次快照最多传 768 KiB 的原始缩略图，余下的在后续刷新中补齐。没有标识就不复用旧图。电脑、助手、归属设备和标识一致才会复用。群聊按成员 ID 复用联系人头像。

没有上传头像时，手机显示电脑端绘制的静态图。两端共用 `ios/AlcoveMobile/ContactFaces.png` 和同名 JSON 索引。电脑端调整头像、配色或执行者目录后，在仓库根目录运行以下命令更新两份资源。

```sh
ALCOVE_UPDATE_CONTACT_FACES=1 go test ./internal/shell -run '^TestMobileContactFaces$' -count=1
```

## 远程操作方法

| 方法 | 权限 | 其他参数 | 返回值和约定 |
| --- | --- | --- | --- |
| remote.files.list | 读 | path | entries 数组，每项包含 path、directory、size。根目录传空字符串，路径以 / 分隔，不跟随链接，不显示点开头的文件和目录 |
| remote.files.search | 读 | path、query | 同上，内容命中时有 line（从 1 开始）。递归搜索名称和 512 KiB 内的文本，跳过 node_modules。列表或搜索结果有 truncated 标记 |
| remote.files.read | 读 | path | revision 与 text（UTF-8，至多 1 MiB），或 revision、mime 与 data（图片或 PDF，Base64，原始至多 6 MiB） |
| remote.files.write | 写 | path、revision、text | 新 revision。只能修改已有文本，版本冲突需重新读取 |
| remote.git.status | 读 | 无 | branch、revision（分支、HEAD 与暂存内容的版本）和 files，每项为 path 与两列 status，沿用 Git porcelain v1 |
| remote.git.stage | 写 | paths 字符串数组 | 指定文件，至多 500 项 |
| remote.git.commit | 写 | message、branch、revision | 仅提交已审阅的暂存内容，版本不符时重新读取 |
| remote.git.push | 写 | head 为当前分支名、confirmed 为 true | 确认后普通推送到 origin 的同名分支 |
| remote.pr.list | 读 | 无 | checksBase 为 true 时支持校验合并目标。prs，最多 50 条打开的 GitHub PR，含 number、title、body、url、headRefName、baseRefName、headRefOid、isDraft、mergeable、reviewDecision |
| remote.pr.merge | 写 | number、head 为已审阅的 headRefOid、base 为 baseRefName、strategy 为 merge、squash 或 rebase、confirmed 为 true | 二次确认后才能发出。使用电脑已有的 GitHub CLI 及其凭据 |
| remote.terminal.start | 写 | program 为 shell | sessionId，后续用现有 terminal.watch 与 terminal.input |
| remote.task.sendFiles | 写 | 与 remote.task.send 相同，另加 attachments 数组 | 复用任务发送返回值。附件为 name 和 Base64 的 data，最多 10 个、合计 8 MiB。终端不接受附件，旧宿主报方法不存在时请勿自动降级成纯文本 |

以下方法按电脑调用，不带 workspaceId。

| 方法 | 权限 | 参数及返回值 |
| --- | --- | --- |
| remote.automation.list | 读 | 返回 automations，字段见 internal/app/automations.go，paused 缺失即未暂停，时间为 RFC 3339 |
| remote.automation.setPaused | 写 | bot、id、paused 布尔值 |
| remote.bot.list | 写 | 返回 bots 数组，含自建助手的 id、name、signature、soul、revision。支持技能管理时另有 canManageSkills。指令正文仅完全控制可读 |
| remote.bot.skills | 写 | 自建助手的 id。返回 skills 数组，含 name、description、scope、plugin、selected 和 available，不返回技能正文或目录 |
| remote.bot.save | 写 | name、signature、soul。编辑还要原 id 和 revision。可传 skillChanges（技能名到选中状态的映射），未指定的技能保持原样。返回保存后的助手 |
| remote.activity.list | 读 | 「新完成」动态，新的在前，最多 200 条。返回 entries，每项含 id、workspaceId、taskId、title、who（执行者）、outcome（done、failed 或 stopped）、preview（最后一条回复的前三行）、at（RFC 3339）和 unread。unread 就是快照里该任务的 unread：只有任务未读时它最新的一条算未读，不另存一份 |
| remote.activity.read | 写 | workspaceId 与 taskId 把该任务标为已读（与在电脑上打开任务相同）；或 all 为 true 全部已读 |
| remote.activity.clear | 写 | ids 字符串数组清除这些条目；或 read 为 true 清除所有已读条目。清除一条未读条目时任务也会标为已读 |
| remote.usage | 读 | 复用 UsageReport 的字段名 Month、Total、Workspaces、Days，各项含 Input、Output、CacheRead、CacheWrite、Total、Replies。无数据的数组可能为 null |
| remote.room.list | 读 | 返回 rooms 数组（从不是 null），每项含 id、name、members（id、name、avatar）、goal、last（sender、text、at、failed）、replying、paused、pauseReason、waitingPoint、waitingPointId（确认时原样带回）、activeCards、queuedCards、doneCards、totalCards。可选字段为空时省略。没有群聊接口的旧电脑回 -32601，手机不显示群聊。含组织成员的群不返回 |
| remote.room.history | 读 | roomId，可选 limit（默认 100，最多 500，取最新的）。返回 roomId、room（同列表的一项）、posts（最旧在前，每项 sender、text、at、failed；sender「我」是主人）和 before（还有多少更早的）。所有消息合计不超过约 512 KB：放不下的旧消息不给并计入 before；最新一条一定给，单条过长时截到 16 KB 并在末尾注明 |
| remote.room.send | 写 | roomId、id、text。id 是手机的，同一条重发只发一次（回 again:true）。群不存在、内容为空或超过 16 KiB、@ 了不在群里的成员、成员正在回复，都回 -32602 并说明原因，不消耗 id。主人的消息写进群后才回答；写入失败也回 -32602 并归还 id。成员的回复在电脑上后台进行，手机收到 remote.stateChanged（reason 为 rooms）后重新读取，回复结束时还会再通知一次（那时 replying 为 false） |
| remote.room.stop | 写 | roomId。停止正在进行的回复，还没回答的成员不再回答。返回 stopped（是否有回复被停止） |
| remote.room.setPaused | 写 | roomId、paused。主人暂停或恢复群；返回 paused 和 pauseReason |

stop、setPaused、confirmPoint 和读、发一样拒绝含组织成员的群（回「没有这个群聊」）。
| remote.room.confirmPoint | 写 | roomId、milestoneId（列表里等待节点的 waitingPointId；不带则确认正在等待的那个）。关键节点「看过了，继续」；没有在等待的节点，或带来的 id 不是正在等待的那个（手机上的页面已过时），回 -32602 并提示刷新，什么都不确认 |

群聊的成员只有主人自己的 Bot 和内置执行者，组织的 Bot 不会进群，手机也读不到组织的群。电脑上群有任何变化（新消息、暂停、关键节点）都会广播 remote.stateChanged（reason 为 rooms），手机收到后重新拉取 room.list 和打开的群的 room.history。

任务未读状态只有一份：快照 tasks 里每个任务的 unread（电脑侧栏的「有新消息」、任务菜单的「标记为未读」、「新完成」的未读都读它）。上面三个 activity 方法改动后宿主广播 remote.stateChanged（reason 为 activity），在电脑上读过或标为未读时也一样，手机收到后重新拉取快照或动态即可。

iOS 按电脑、项目、会话保存待发消息和草稿。只有明确离线时排队的消息才在重连后自动发送，失败或应用重启后需用户检查并重试。终端输入不排队。
