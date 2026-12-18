# bot 干活靠得住：技能和规矩传到位、漏做的不放行、试跑看内容、断了会说

真实的 Alcove、daily 插件和 Index，模型是脚本。darwin/arm64 · 2026-12-18T04:39:46Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| bot 知道自己带来的技能，读得到正文，也读得到正文里提到的文件 | PASS | "{\"content\":\"---\\nname: house-rules\\ndescription: 改代码时的规矩\\n---\\n\\n写法见 [写法](references/style.md)。\\n\",\"dir\":\"/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae92140903/data/bots/ru… |
| bot 的大脑读不到 Alcove 自己的数据（控制令牌）；主人发给它的附件复制进它自己的文件夹，读得到 | PASS | "这是 Alcove 自己的数据（对话、设置和令牌），bot 不能读：/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae92140903/data" |
| 替它干活的执行者拿到它的设定和技能，并且读得到 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae92140903/data/bot-skills/rules/house-rules/SKILL.md |
| 交出去的只有技能的副本，bot 的记忆没有跟着出去 | PASS |  |
| bot.json 里有 Def 没有的字段（description）：规格书不收，说该写哪个字段、去哪看字段表 | PASS | jsonrpc -32602: bot.json 里有不认识的字段：description（要写的是 signature 吧）。字段见 op=tools 的 bot_json |
| op=tools 给出 bot.json 的全部字段和说明（从 Def 生成），不用去翻源码 | PASS | 4350 字节 |
| op=open 猜错了 id：说本机能改的 bot 的 id 和名字（不列第一方的） | PASS | jsonrpc -32602: 联系人里没有住在本机的 "guanggan"。本机能改的 bot（id 和名字）：bare（光杆）、rules（规矩） |
| op=open 一个只配了名字的 bot：列出它空着的设置（签名、触发、工具、手），附字段表，提示主人没说清就先问 | PASS | ["signature 没写：联系人列表里名字下面没有一句话介绍","brain 没写：用 Index 运行时和主人的默认凭据、默认模型（要固定别的模型才写）","triggers 是空的：没写这个 bot 怎么接活（chat 对话、card 看板卡片、schedule 定时、file 文件）","tools 是空的：白名单里没有内置工具（记忆、待办、定时、看板建卡、沙盒）也没有插件工具","hands 没开沙盒、也没有执行者：这个 bot 不能跑命令、改文件，也起不了 Claude Code、Codex"] |
| 规格书卡片给主人看 bot.json 实际设了什么、还空着什么 | PASS | 规格书：「前端」（front）

改前端的 bot。

设置：
- 触发：对话里叫它
- 工具：memory_*
- 要的插件：无
- 能去哪些设备：允许跑 bot 的全部设备
- 沙盒：不开沙盒
- 执行者：无
- 能不能碰工作区：不碰
- 网络：不联网
- 密钥：无
- 外发目标：不外发
- 能给谁派卡：不派
- 预算：缺省

还没配置：
- signature 没写：联系人列表里名字下面没有… |
| 标给 Mason 却没有要他写什么的部件：不放行，说是哪一个 | PASS |  |
| 技能只抄了正文、丢了附带文件（连正文没提到的也算），或部件表里的技能没做：检查不过，逐个列出 | PASS | {"errors":["skills/gxqt-style/SKILL.md 提到的文件没有带上：references/base.md、scripts/check.sh。已有的技能用 skills_from 整个复制","skills/gxqt-style 少了来源 /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae92140903/codex/skills/gxqt-style 里的 3/4 个文件：references/base.md、scripts/check.sh、templates/page.vue。用 skills_from 把整个文件夹复制过来","部件「分诊」要的技能 skills/triage 没有做"],"ok":false} |
| 检查没过时再 op=open：不让清掉主人确认过的草稿，说直接改好再 generate | PASS |  |
| 不能从 Alcove 自己的数据文件夹里复制 | PASS |  |
| 已有的技能整个文件夹复制，附带文件一个不少，检查通过并开始试跑 | PASS | 来源 4 个文件，草稿缺 0 个 |
| 只提到期望的词、没真做到：不通过，写明哪里没做到 | PASS | 只说稍后给改动清单，没有给出清单 |
| 换了说法但真做到了：通过 | PASS | 要动的文件：home.vue（换标题）、home.css（改间距）。你同意我就开始。
好 |
| 没等到回答：写「一句回答也没有」，不说缺哪个词 | PASS | 等了 30 秒，一句回答也没有 |
| 跑到一半运行时没了：对话里马上说这一轮断了、怎么接着做 | PASS | 20:39 开始的这一轮中途断了，没有做完。运行它的程序意外退出了。

回「继续」，我就接着做。 |
| 回「继续」，同一个对话接着往下做 | PASS |  |
| 跑到一半 Alcove 关了：再打开时说上次那一轮没做完，只说一次 | PASS |  |
