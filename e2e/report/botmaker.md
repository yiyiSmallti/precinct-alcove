# dsh：未安装 · ADR 0012 B5：造 bot（访谈、规格书、组装、生成、检查、试跑、确认页、加为联系人、维护）

darwin/arm64 · 2026-12-18T03:59:22Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 首次启动种下第一方「造 bot」（maker，第 2 版带 bot_make）和「编码」（code） | PASS | maker v3 tools [web_search web_fetch memory_* card_* bot_make] |
| 安装 daily 并握手：它做各个 bot 的大脑，给「造 bot」声明 botmaker | PASS |  |
| 访谈：造 bot 用 bot_make ask 发三张带选项的提问卡（第几轮/共五轮），主人逐个回答 | PASS | {
        "kind": "choice",
        "of": 5,
        "options": [
          "每天早上 9 点",
          "工作日早上 9 点"
        ],
        "question": "什么时候提醒你？",
        "round": 1
      } |
| 规格书：spec 把 BOT.md、bot.json 草稿、SOUL.md 和访谈记录写进草稿区，对话里出「按这个做 / 再改改」 | PASS | 规格书：「早安待办」（morning-todo） |
| 待确认：主人回「按这个做」之前，generate 被宿主拒绝 | PASS | "{\"error\":\"规格书还没确认：等主人回「按这个做」\"}" |
| 组装：tools 列出可复用的内置工具与已装插件 | PASS | "{\"bot_json\":[{\"key\":\"id\",\"type\":\"string\",\"what\":\"bot 的 id：小写字母、数字和 -，最多 40 个\",\"host\":true},{\"key\":\"version\",\"type\":\"int\",\"what\":\"版本\… |
| 生成与检查：按这个做之后 generate 写技能、试跑用例和部件表，第 9 节检查全过 | PASS | "{\"check\":{\"ok\":true},\"commit\":\"1bd4320\",\"draft\":\"morning-todo\",\"next\":\"检查全过，开始试跑；结果我会发在对话里\",\"stage\":\"trial\"}" |
| 草稿区 git 管版本：规格书、生成、试跑各一次提交；部件表注明每个部件的来源 | PASS | 试跑第 1 轮：2/2 ← 生成 r1.1 ← 规格书 r1 |
| 试跑：草稿作为临时 bot（自己的 SOUL、空记忆、外发打桩）逐个跑用例，定时用例立即触发，2/2 通过，报告写 trial.md | PASS | 「早安待办」试跑全过（2/2）。 |
| 试跑结束后临时 bot 的文件夹清掉、不进联系人 | PASS |  |
| 确认页：头像、名字、签名、来源和权限清单（触发、工具、插件、设备、工作区、网络、密钥、外发、派卡、预算）；确认前不是联系人 | PASS | 触发=对话里叫它、定时 0 9 * * 1-5 Asia/Shanghai：整理今天的待办；工具=todo_list、memory_read；要的插件=无；能去哪些设备=只在设备上；沙盒=不开沙盒；执行者=无；能不能碰工作区=不碰；网络=不联网；密钥=无；外发目标=不外发；能给谁派卡=不派；预算=每天 2 张卡 |
| 过期的确认页（页面版本对不上）确认不了 | PASS | 确认页已经过期：草稿 morning-todo 在这期间变了，请重新打开确认页 |
| 加为联系人：主人确认后 bot 文件夹装进 bots/morning-todo（来源「自己做的」，第 1 版），造 bot 在对话里说一句 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae4210043061/data/bots/morning-todo |
| 首次运行：给新联系人发「今天有什么待办？」，它自己的大脑（SOUL 加底线）调 todo_list 后回答 | PASS |  |
| 要 * 网络的 bot：确认页上「网络：放开全部（*）」单独一项，缺省不勾 | PASS | {"key":"network-all","label":"网络：放开全部（*）","value":"任何网站","tick":"network:*","checked":false} |
| 不勾就确认：装好的 bot.json 里没有 *，网络只走白名单（这里为空） | PASS | network [] |
| 超过 200 行的脚本：不写进草稿，变成一张派给「编码」的卡片（造 bot 提议，主人点派出才开工），草稿停在等编码；卡片绑定草稿的工作区，派出后执行者有处可跑 | PASS | card-616a035a1bb1「为 bot「网页巡检」写脚本 scripts/pdf_extract.py」proposed origin bot:maker workspace 69fabb1f7761 |
| 维护：open 打开已有的 bot，重写规格书、生成、试跑；确认页只列变化（工具、网络），扩大的标红 | PASS | 工具=todo_list、memory_read、web_fetch(expanded=true)；网络=api.github.com(expanded=true) |
| 确认后更新到第 2 版，记忆目录留着 | PASS | v2 network [api.github.com] |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |

## 规格书 BOT.md（morning-todo）

```markdown
## 目的
工作日早上 9 点把今天的待办整理成一段提醒，发在和主人的对话里。

## 触发
对话、定时（工作日 9:00 Asia/Shanghai）。

## 部件
- 读待办：内置 todo_list
- 记忆：内置 memory_read
- 整理方法：技能 skills/morning

## 权限
不联网、不外发、不派卡。

## 例子与验收
- 问「今天有什么待办？」→ 以「早上好」开头列出待办
- 定时触发 → 一段待办提醒
```

## 访谈记录 interview.md

```markdown
# 访谈记录

- **Loom**（12-17 19:58）：（1/5）什么时候提醒你？
  1. 每天早上 9 点
  2. 工作日早上 9 点
- **主人**（12-17 19:58）：工作日早上 9 点
- **Loom**（12-17 19:58）：（2/5）提醒发到哪里？
  1. 就在我们的对话里
  2. 发飞书
- **主人**（12-17 19:58）：就在我们的对话里
- **Loom**（12-17 19:58）：（3/5）要用哪些工具？
  1. 只看我的待办
  2. 还要联网查天气
- **主人**（12-17 19:58）：只看我的待办
```

## 部件表 parts.md

```markdown
# 部件表

| 部件 | 来源 | 说明 |
| --- | --- | --- |
| 身份 | 新写 SOUL | SOUL.md：早安待办 |
| 读待办 | 内置工具 | todo_list |
| 定时 | 内置工具 | schedule 触发 |
| 整理方法 | 新写技能 | skills/morning |
```

## 试跑报告 trial.md

```markdown
# 试跑报告：早安待办（morning-todo）第 1 轮

- 设备：设备A（设备：试跑在造 bot 的设备上做）
- 开始：2026-12-18T03:58:41Z
- 结束：2026-12-18T03:58:44Z
- 结果：2/2 通过
- 打桩：外发（飞书、QQ、微信）：试跑 bot 没有外部通道
- 打桩：派卡：试跑 bot 建卡一律被拒
- 打桩：记忆：空库
- 打桩：密钥：主人确认前不注入

| 用例 | 触发 | 结果 | 证据 |
| --- | --- | --- | --- |
| examples/chat.md | chat | 通过 | 早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。<br>好 |
| examples/schedule.md | schedule | 通过 | 早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。<br>好 |
```

## 添加联系人确认页（morning-todo）

```json
{
  "stamp": "r1.1.2026-12-18T03:58:44.530771Z",
  "draft": "morning-todo",
  "id": "morning-todo",
  "name": "早安待办",
  "signature": "工作日早上 9 点把今天的待办整理成一段提醒",
  "source": "self",
  "version": 1,
  "items": [
    {
      "key": "triggers",
      "label": "触发",
      "value": "对话里叫它、定时 0 9 * * 1-5 Asia/Shanghai：整理今天的待办",
      "checked": false
    },
    {
      "key": "tools",
      "label": "工具",
      "value": "todo_list、memory_read",
      "checked": false
    },
    {
      "key": "plugins",
      "label": "要的插件",
      "value": "无",
      "checked": false
    },
    {
      "key": "devices",
      "label": "能去哪些设备",
      "value": "只在设备上",
      "checked": false
    },
    {
      "key": "sandbox",
      "label": "沙盒",
      "value": "不开沙盒",
      "checked": false
    },
    {
      "key": "executors",
      "label": "执行者",
      "value": "无",
      "checked": false
    },
    {
      "key": "workspaces",
      "label": "能不能碰工作区",
      "value": "不碰",
      "checked": false
    },
    {
      "key": "network",
      "label": "网络",
      "value": "不联网",
      "checked": false
    },
    {
      "key": "secrets",
      "label": "密钥",
      "value": "无",
      "checked": false
    },
    {
      "key": "send",
      "label": "外发目标",
      "value": "不外发",
      "checked": false
    },
    {
      "key": "assign",
      "label": "能给谁派卡",
      "value": "不派",
      "checked": false
    },
    {
      "key": "budget",
      "label": "预算",
      "value": "每天 2 张卡",
      "checked": false
    }
  ],
  "check": {
    "ok": true
  },
  "trial": {
    "round": 1,
    "device": "设备A",
    "deviceWhy": "设备：试跑在造 bot 的设备上做",
    "started": "2026-12-18T03:58:41.038126Z",
    "ended": "2026-12-18T03:58:44.530771Z",
    "cases": [
      {
        "file": "examples/chat.md",
        "trigger": "chat",
        "input": "今天有什么待办？",
        "pass": true,
        "evidence": "早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。\n好"
      },
      {
        "file": "examples/schedule.md",
        "trigger": "schedule",
        "input": "",
        "pass": true,
        "evidence": "早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。\n好"
      }
    ],
    "passed": 2,
    "stubbedOut": [
      "外发（飞书、QQ、微信）：试跑 bot 没有外部通道",
      "派卡：试跑 bot 建卡一律被拒",
      "记忆：空库",
      "密钥：主人确认前不注入"
    ]
  },
  "spec": "## 目的\n工作日早上 9 点把今天的待办整理成一段提醒，发在和主人的对话里。\n\n## 触发\n对话、定时（工作日 9:00 Asia/Shanghai）。\n\n## 部件\n- 读待办：内置 todo_list\n- 记忆：内置 memory_read\n- 整理方法：技能 skills/morning\n\n## 权限\n不联网、不外发、不派卡。\n\n## 例子与验收\n- 问「今天有什么待办？」→ 以「早上好」开头列出待办\n- 定时触发 → 一段待办提醒"
}
```

## 给编码 bot 的卡片

```markdown
为 bot「网页巡检」写脚本 scripts/pdf_extract.py

Loom 在做 bot「网页巡检」（web-watch），它要的脚本 `scripts/pdf_extract.py` 超出 Loom 自己写的界线（≤ 200 行、只用标准库、不装依赖），交给你写。

- 要做什么：scripts/pdf_extract.py 有 250 行，超过 200 行。造 bot 写的草稿如下，照它的意思重写：

```
import sys
x1 = 1  # 解析 PDF 的第 1 步
x2 = 2  # 解析 PDF 的第 2 步
x3 = 3  # 解析 PDF 的第 3 步
x4 = 4  # 解析 PDF 的第 4 步
x5 = 5  # 解析 PDF 的第 5 步
x6 = 6  # 解析 PDF 的第 6 步
x7 = 7  # 解析 PDF 的第 7 步
x8 = 8  # 解析 PDF 的第 8 步
x9 = 9  # 解析 PDF 的第 9 步
x10 = 10  # 解析 PDF 的第 10 步
x11 = 11  # 解析 PDF 的第 11 步
x12 = 12  # 解析 PDF 的第 12 步
x13 = 13  # 解析 PDF 的第 13 步
x14 = 14  # 解析 PDF 的第 14 步
x15 = 15  # 解析 PDF 的第 15 步
x16 = 16  # 解析 PDF 的第 16 步
x17 = 17  # 解析 PDF 的第 17 步
x18 = 18  # 解析 PDF 的第 18 步
x19 = 19  # 解析 PDF 的第 19 步
x20 = 20  # 解析 PDF 的第 20 步
x21 = 21  # 解析 PDF 的第 21 步
x22 = 22  # 解析 PDF 的第 22 步
x23 = 23  # 解析 PDF 的第 23 步
x24 = 24  # 解析 PDF 的第 24 步
x25 = 25  # 解析 PDF 的第 25 步
x26 = 26  # 解析 PDF 的第 26 步
x27 = 27  # 解析 PDF 的第 27 步
x28 = 28  # 解析 PDF 的第 28 步
x29 = 29  # 解析 PDF 的第 29 步
x30 = 30  # 解析 PDF 的第 30 步
x31 = 31  # 解析 PDF 的第 31 步
x32 = 32  # 解析 PDF 的第 32 步
x33 = 33  # 解析 PDF 的第 33 步
x34 = 34  # 解析 PDF 的第 34 步
x35 = 35  # 解析 PDF 的第 35 步
x36 = 36  # 解析 PDF 的第 36 步
x37 = 37  # 解析 PDF 的第 37 步
x38 = 38  # 解析 PDF 的第 38 步
x39 = 39  # 解析 PDF 的第 39 步
x40 = 40  # 解析 PDF 的第 40 步
x41 = 41  # 解析 PDF 的第 41 步
x42 = 42  # 解析 PDF 的第 42 步
x43 = 43  # 解析 PDF 的第 43 步
x44 = 44  # 解析 PDF 的第 44 步
x45 = 45  # 解析 PDF 的第 45 步
x46 = 46  # 解析 PDF 的第 46 步
x47 = 47  # 解析 PDF 的第 47 步
x48 = 48  # 解析 PDF 的第 48 步
x49 = 49  # 解析 PDF 的第 49 步
x50 = 50  # 解析 PDF 的第 50 步
x51 = 51  # 解析 PDF 的第 51 步
x52 = 52  # 解析 PDF 的第 52 步
x53 = 53  # 解析 PDF 的第 53 步
x54 = 54  # 解析 PDF 的第 54 步
x55 = 55  # 解析 PDF 的第 55 步
x56 = 56  # 解析 PDF 的第 56 步
x57 = 57  # 解析 PDF 的第 57 步
x58 = 58  # 解析 PDF 的第 58 步
x59 = 59  # 解析 PDF 的第 59 步
x60 = 60  # 解析 PDF 的第 60 步
x61 = 61  # 解析 PDF 的第 61 步
x62 = 62  # 解析 PDF 的第 62 步
x63 = 63  # 解析 PDF 的第 63 步
x64 = 64  # 解析 PDF 的第 64 步
x65 = 65  # 解析 PDF 的第 65 步
x66 = 66  # 解析 PDF 的第 66 步
x67 = 67  # 解析 PDF 的第 67 步
x68 = 68  # 解析 PDF 的第 68 步
x69 = 69  # 解析 PDF 的第 69 步
x70 = 70  # 解析 PDF 的第 70 步
x71 = 71  # 解析 PDF 的第 71 步
x72 = 72  # 解析 PDF 的第 72 步
x73 = 73  # 解析 PDF 的第 73 步
x74 = 74  # 解析 PDF 的第 74 步
x75 = 75  # 解析 PDF 的第 75 步
x76 = 76  # 解析 PDF 的第 76 步
x77 = 77  # 解析 PDF 的第 77 步
x78 = 78  # 解析 PDF 的第 78 步
x79 = 79  # 解析 PDF 的第 79 步
x80 = 80  # 解析 PDF 的第 80 步
x81 = 81  # 解析 PDF 的第 81 步
x82 = 82  # 解析 PDF 的第 82 步
x83 = 83  # 解析 PDF 的第 83 步
x84 = 84  # 解析 PDF 的第 84 步
x85 = 85  # 解析 PDF 的第 85 步
x86 = 86  # 解析 PDF 的第 86 步
x87 = 87  # 解析 PDF 的第 87 步
x88 = 88  # 解析 PDF 的第 88 步
x89 = 89  # 解析 PDF 的第 89 步
x90 = 90  # 解析 PDF 的第 90 步
x91 = 91  # 解析 PDF 的第 91 步
x92 = 92  # 解析 PDF 的第 92 步
x93 = 93  # 解析 PDF 的第 93 步
x94 = 94  # 解析 PDF 的第 94 步
x95 = 95  # 解析 PDF 的第 95 步
x96 = 96  # 解析 PDF 的第 96 步
x97 = 97  # 解析 PDF 的第 97 步
x98 = 98  # 解析 PDF 的第 98 步
x99 = 99  # 解析 PDF 的第 99 步
x100 = 100  # 解析 PDF 的第 100 步
x101 = 101  # 解析 PDF 的第 101 步
x102 = 102  # 解析 PDF 的第 102 步
x103 = 103  # 解析 PDF 的第 103 步
x104 = 104  # 解析 PDF 的第 104 步
x105 = 105  # 解析 PDF 的第 105 步
x106 = 106  # 解析 PDF 的第 106 步
x107 = 107  # 解析 PDF 的第 107 步
x108 = 108  # 解析 PDF 的第 108 步
x109 = 109  # 解析 PDF 的第 109 步
x110 = 110  # 解析 PDF 的第 110 步
x111 = 111  # 解析 PDF 的第 111 步
x112 = 112  # 解析 PDF 的第 112 步
x113 = 113  # 解析 PDF 的第 113 步
x114 = 114  # 解析 PDF 的第 114 步
x115 = 115  # 解析 PDF 的第 115 步
x116 = 116  # 解析 PDF 的第 116 步
x117 = 117  # 解析 PDF 的第 117 步
x118 = 118  # 解析 PDF 的第 118 步
x119 = 119  # 解析 PDF 的第 119 步
x120 = 120  # 解析 PDF 的第 120 步
x121 = 121  # 解析 PDF 的第 121 步
x122 = 122  # 解析 PDF 的第 122 步
x123 = 123  # 解析 PDF 的第 123 步
x124 = 124  # 解析 PDF 的第 124 步
x125 = 125  # 解析 PDF 的第 125 步
x126 = 126  # 解析 PDF 的第 126 步
x127 = 127  # 解析 PDF 的第 127 步
x128 = 128  # 解析 PDF 的第 128 步
x129 = 129  # 解析 PDF 的第 129 步
x130 = 130  # 解析 PDF 的第 130 步
x131 = 131  # 解析 PDF 的第 131 步
x132 = 132  # 解析 PDF 的第 132 步
x133 = 133  # 解析 PDF 的第 133 步
x134 = 134  # 解析 PDF 的第 134 步
x135 = 135  # 解析 PDF 的第 135 步
x136 = 136  # 解析 PDF 的第 136 步
x137 = 137  # 解析 PDF 的第 137 步
x138 = 138  # 解析 PDF 的第 138 步
x139 = 139  # 解析 PDF 的第 139 步
x140 = 140  # 解析 PDF 的第 140 步
x141 = 141  # 解析 PDF 的第 141 步
x142 = 142  # 解析 PDF 的第 142 步
x143 = 143  # 解析 PDF 的第 143 步
x144 = 144  # 解析 PDF 的第 144 步
x145 = 145  # 解析 PDF 的第 145 步
x146 = 146  # 解析 PDF 的第 146 步
x147 = 147  # 解析 PDF 的第 147 步
x148 = 148  # 解析 PDF 的第 148 步
x149 = 149  # 解析 PDF 的第 149 步
x150 = 150  # 解析 PDF 的第 150 步
x151 = 151  # 解析 PDF 的第 151 步
x152 = 152  # 解析 PDF 的第 152 步
x153 = 153  # 解析 PDF 的第 153 步
x154 = 154  # 解析 PDF 的第 154 步
x155 = 155  # 解析 PDF 的第 155 步
x156 = 156  # 解析 PDF 的第 156 步
x157 = 157  # 解析 PDF 的第 157 步
x158 = 158  # 解析 PDF 的第 158 步
x159 = 159  # 解析 PDF 的第 159 步
x160 = 160  # 解析 PDF 的第 160 步
x161 = 161  # 解析 PDF 的第 161 步
x162 = 162  # 解析 PDF 的第 162 步
x163 = 163  # 解析 PDF 的第 163 步
x164 = 164  # 解析 PDF 的第 164 步
x165 = 165  # 解析 PDF 的第 165 步
x166 = 166  # 解析 PDF 的第 166 步
x167 = 167  # 解析 PDF 的第 167 步
x168 = 168  # 解析 PDF 的第 168 步
x169 = 169  # 解析 PDF 的第 169 步
x170 = 170  # 解析 PDF 的第 170 步
x171 = 171  # 解析 PDF 的第 171 步
x172 = 172  # 解析 PDF 的第 172 步
x173 = 173  # 解析 PDF 的第 173 步
x174 = 174  # 解析 PDF 的第 174 步
x175 = 175  # 解析 PDF 的第 175 步
x176 = 176  # 解析 PDF 的第 176 步
x177 = 177  # 解析 PDF 的第 177 步
x178 = 178  # 解析 PDF 的第 178 步
x179 = 179  # 解析 PDF 的第 179 步
x180 = 180  # 解析 PDF 的第 180 步
x181 = 181  # 解析 PDF 的第 181 步
x182 = 182  # 解析 PDF 的第 182 步
x183 = 183  # 解析 PDF 的第 183 步
x184 = 184  # 解析 PDF 的第 184 步
x185 = 185  # 解析 PDF 的第 185 步
x186 = 186  # 解析 PDF 的第 186 步
x187 = 187  # 解析 PDF 的第 187 步
x188 = 188  # 解析 PDF 的第 188 步
x189 = 189  # 解析 PDF 的第 189 步
x190 = 190  # 解析 PDF 的第 190 步
x191 = 191  # 解析 PDF 的第 191 步
x192 = 192  # 解析 PDF 的第 192 步
x193 = 193  # 解析 PDF 的第 193 步
x194 = 194  # 解析 PDF 的第 194 步
x195 = 195  # 解析 PDF 的第 195 步
x196 = 196  # 解析 PDF 的第 196 步
x197 = 197  # 解析 PDF 的第 197 步
x198 = 198  # 解析 PDF 的第 198 步
x199 = 199  # 解析 PDF 的第 199 步
x200 = 200  # 解析 PDF 的第 200 步
x201 = 201  # 解析 PDF 的第 201 步
x202 = 202  # 解析 PDF 的第 202 步
x203 = 203  # 解析 PDF 的第 203 步
x204 = 204  # 解析 PDF 的第 204 步
x205 = 205  # 解析 PDF 的第 205 步
x206 = 206  # 解析 PDF 的第 206 步
x207 = 207  # 解析 PDF 的第 207 步
x208 = 208  # 解析 PDF 的第 208 步
x209 = 209  # 解析 PDF 的第 209 步
x210 = 210  # 解析 PDF 的第 210 步
x211 = 211  # 解析 PDF 的第 211 步
x212 = 212  # 解析 PDF 的第 212 步
x213 = 213  # 解析 PDF 的第 213 步
x214 = 214  # 解析 PDF 的第 214 步
x215 = 215  # 解析 PDF 的第 215 步
x216 = 216  # 解析 PDF 的第 216 步
x217 = 217  # 解析 PDF 的第 217 步
x218 = 218  # 解析 PDF 的第 218 步
x219 = 219  # 解析 PDF 的第 219 步
x220 = 220  # 解析 PDF 的第 220 步
x221 = 221  # 解析 PDF 的第 221 步
x222 = 222  # 解析 PDF 的第 222 步
x223 = 223  # 解析 PDF 的第 223 步
x224 = 224  # 解析 PDF 的第 224 步
x225 = 225  # 解析 PDF 的第 225 步
x226 = 226  # 解析 PDF 的第 226 步
x227 = 227  # 解析 PDF 的第 227 步
x228 = 228  # 解析 PDF 的第 228 步
x229 = 229  # 解析 PDF 的第 229 步
x230 = 230  # 解析 PDF 的第 230 步
x231 = 231  # 解析 PDF 的第 231 步
x232 = 232  # 解析 PDF 的第 232 步
x233 = 233  # 解析 PDF 的第 233 步
x234 = 234  # 解析 PDF 的第 234 步
x235 = 235  # 解析 PDF 的第 235 步
x236 = 236  # 解析 PDF 的第 236 步
x237 = 237  # 解析 PDF 的第 237 步
x238 = 238  # 解析 PDF 的第 238 步
x239 = 239  # 解析 PDF 的第 239 步
x240 = 240  # 解析 PDF 的第 240 步
x241 = 241  # 解析 PDF 的第 241 步
x242 = 242  # 解析 PDF 的第 242 步
x243 = 243  # 解析 PDF 的第 243 步
x244 = 244  # 解析 PDF 的第 244 步
x245 = 245  # 解析 PDF 的第 245 步
x246 = 246  # 解析 PDF 的第 246 步
x247 = 247  # 解析 PDF 的第 247 步
x248 = 248  # 解析 PDF 的第 248 步
x249 = 249  # 解析 PDF 的第 249 步

```
- 估计 251 行；不装依赖
- 工作区：`/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae4210043061/scratch/造 bot/web-watch`（草稿区的克隆，卡片已绑定它）
- 网络白名单：*

交付：合进这个工作区的 `scripts/pdf_extract.py`，合并前主人确认（ADR 0011 第 3 节）；造 bot 再 op=generate 时把它取回草稿区。脚本只在 bot 的沙盒里跑。
```

## 维护时的确认页（只列变化）

```json
{
  "stamp": "r2.1.2026-12-18T03:59:22.385829Z",
  "draft": "morning-todo",
  "id": "morning-todo",
  "name": "早安待办",
  "signature": "工作日早上 9 点把今天的待办整理成一段提醒",
  "source": "self",
  "version": 2,
  "base": 1,
  "items": [
    {
      "key": "tools",
      "label": "工具",
      "value": "todo_list、memory_read、web_fetch",
      "changed": true,
      "expanded": true,
      "checked": false
    },
    {
      "key": "network",
      "label": "网络",
      "value": "api.github.com",
      "changed": true,
      "expanded": true,
      "checked": false
    }
  ],
  "check": {
    "ok": true
  },
  "trial": {
    "round": 1,
    "device": "设备A",
    "deviceWhy": "设备：试跑在造 bot 的设备上做",
    "started": "2026-12-18T03:58:47.699074Z",
    "ended": "2026-12-18T03:59:22.385829Z",
    "cases": [
      {
        "file": "examples/chat.md",
        "trigger": "chat",
        "input": "今天有什么待办？",
        "pass": true,
        "evidence": "早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。\n好"
      },
      {
        "file": "examples/schedule.md",
        "trigger": "schedule",
        "input": "",
        "pass": true,
        "evidence": "早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。\n好"
      }
    ],
    "passed": 2,
    "stubbedOut": [
      "外发（飞书、QQ、微信）：试跑 bot 没有外部通道",
      "派卡：试跑 bot 建卡一律被拒",
      "记忆：空库",
      "密钥：主人确认前不注入"
    ]
  },
  "spec": "## 目的\n工作日早上 9 点把今天的待办整理成一段提醒，发在和主人的对话里。\n\n## 触发\n对话、定时（工作日 9:00 Asia/Shanghai）。\n\n## 部件\n- 读待办：内置 todo_list\n- 记忆：内置 memory_read\n- 整理方法：技能 skills/morning\n\n## 权限\n不联网、不外发、不派卡。\n\n## 例子与验收\n- 问「今天有什么待办？」→ 以「早上好」开头列出待办\n- 定时触发 → 一段待办提醒\n\n## 第 2 版\n加上 GitHub 上分给主人的 Issue（api.github.com）。"
}
```

