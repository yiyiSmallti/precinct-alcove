# 派编码活的 bot 大脑也带 pstack：阿桂、只派给编码的、组织的编码；不派编码活的、pstack 缺失或不完整时不带

darwin/arm64 · 2026-12-19T11:40:41Z

复现：`go test -tags e2e ./e2e -run '^TestBotBrainPstack$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。真实 Index 运行时加脚本模型；daily 档的测试插件照 daily 的做法在 bot 文件夹里 runtime.ensure 起大脑、session.prompt 发「/poteto-mode …」；@precinct/pstack 是带 poteto-mode 技能的签名包，按市场的安装流程装上，旁边还装了一个只给个人工作区、自带技能的插件。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 装上签名的 @precinct/pstack（只启用于 personal）、另一个只给个人工作区的技能插件、daily 档的大脑插件 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2788851585/data/plugins/@precinct/pstack/0.1.1/skills |
| 阿桂（hands.executors 有 codex、pi，assign 含 code）的大脑拿到 pstack 的技能目录，且只有它；/poteto-mode 带着 poteto-mode 的正文进了模型请求（隔离了记忆的大脑读得到 pstack 包） | PASS | ALCOVE_PLUGIN_SKILL_DIRS="/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2788851585/data/plugins/@precinct/pstack/0.1.1/skills" · poteto-mode 正文进了模型请求：true |
| 只派卡给编码（assign 含 code、没有 hands.executors）的 bot 大脑也拿到 pstack | PASS | ALCOVE_PLUGIN_SKILL_DIRS="/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2788851585/data/plugins/@precinct/pstack/0.1.1/skills" · poteto-mode 正文进了模型请求：true |
| 不派编码活的 bot 大脑没有 pstack，也没有只给个人工作区的插件技能；/poteto-mode 只是普通文字 | PASS | ALCOVE_PLUGIN_SKILL_DIRS="" · poteto-mode 正文进了模型请求：false |
| 给写手加上 hands.executors 后，它空闲的大脑在下一次 runtime.ensure 时换上带 pstack 的 | PASS | ALCOVE_PLUGIN_SKILL_DIRS="/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2788851585/data/plugins/@precinct/pstack/0.1.1/skills" · poteto-mode 正文进了模型请求：true |
| 组织成员设备上，编码的组织实例（bot-org/bots/code）的大脑同样拿到 pstack | PASS | ALCOVE_PLUGIN_SKILL_DIRS="/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2788851585/data/plugins/@precinct/pstack/0.1.1/skills" · poteto-mode 正文进了模型请求：true |
| pstack 记录为 Incomplete：阿桂的大脑照常起来，没有 pstack | PASS | ALCOVE_PLUGIN_SKILL_DIRS="" · poteto-mode 正文进了模型请求：false |
| 卸掉 pstack：阿桂的大脑照常起来，没有 pstack | PASS | ALCOVE_PLUGIN_SKILL_DIRS="" · poteto-mode 正文进了模型请求：false |
