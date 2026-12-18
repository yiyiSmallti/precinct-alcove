# dsh：未安装 · 造 bot：alcove#116 遗留意见（沙盒工具目录、确认页上的草稿再生成、编码工作区历史分叉、维护保留编码出处、技能来源变了）

darwin/arm64 · 2026-12-18T04:12:30Z

复现：`go test -tags e2e ./e2e -run '^TestBotMakerFindings$' -count=1 -v`。宿主的 bots.make 直接按造 bot 大脑的调用方式驱动（不经模型，用例全是沙盒里的脚本用例）；编码 bot 的交付用草稿工作区里的一次提交模拟。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 工具白名单显式列出 devices_candidates、sandbox_open、sandbox_close：op=tools 列为内置工具，检查通过，脚本用例在沙盒里试跑全过、到确认页 | PASS | {"ok":true} |
| 草稿试跑全过、停在确认页 | PASS | r1.1.2026-12-18T04:12:28.437363Z |
| 确认页上的草稿再 generate、中途失败（准备编码工作区失败）：草稿先离开确认页，旧确认页的 stamp 确认不了，没试跑的文件装不进联系人 | PASS | generate: jsonrpc -32602: 给 Mason 准备工作区：git clone -q /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/data/bots/.drafts/stale-page /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/scratch/造 bot/stale-page: exit status 128: fatal: destination path '/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/scratch/造 bot/stale-page' already exists and is not an empty directory.；stage confirmed；旧 stamp 确认：草稿 stale-page 不在确认页（confirmed） |
| 超过 200 行的 scripts/pdf.sh 交给编码 bot：建卡、绑定草稿工作区、草稿等编码 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/scratch/造 bot/pdf-tool |
| 编码 bot 交付（工作区里一次提交）后 generate：取回草稿区、检查放行交付的长脚本、试跑全过；主人确认加为联系人 | PASS | check {"ok":true} |
| 装好的 bot 记下编码 bot 交付的脚本（.coded.json） | PASS | ["scripts/pdf.sh"] |
| 维护：open 带回编码出处，只改 SOUL 时交付的长脚本原样通过检查，试跑全过到确认页 | PASS | open 后 coded [scripts/pdf.sh]；check {"ok":true} |
| 维护中同一草稿第二次交给编码 bot（两边历史已分叉）：工作区合入草稿区（草稿为准），建第二张卡 | PASS | 合入草稿区 ← 试跑第 1 轮：1/1 ← 规格书 r2 ← 编码 bot 交付 pdf.sh ← 试跑第 1 轮：1/1 ← 交给 Mason 前 ← 生成 r1.1 ← 规格书 r1 |
| 第二次交付取回、试跑全过，确认后更新到第 2 版；.coded.json 记着两个交付的脚本 | PASS | v2；.coded.json ["scripts/pdf.sh","scripts/ocr.sh"] |
| 用 skills_from 整个复制了主人的技能、确认加为联系人：装好的 bot 记下每个技能的来源（.skills-from.json） | PASS | {"weekly":"/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/owner-skills/weekly"} |
| 主人之后在本机改了这个技能（加了一个文件、改了一个）：维护时 op=open 的 gaps 说出多了哪个、改了哪个，草稿带着来源 | PASS | ["brain 没写：用 Index 运行时和主人的默认凭据、默认模型（要固定别的模型才写）","技能 weekly 在主人本机（/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/owner-skills/weekly）上变了：多了 templates/month.md，改了 templates/week.md。要跟上就在 generate 时用 skills_from 重新整个复制；本来就是另写的就不用管"] |
| 不跟上就再生成：检查不过，说技能少了来源里新加的文件 | PASS | {"errors":["skills/weekly 少了来源 /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1551422211/owner-skills/weekly 里的 1/3 个文件：templates/month.md。用 skills_from 把整个文件夹复制过来"],"ok":false} |
| skills_from 重新复制后检查通过、试跑全过，确认后装好的技能和主人本机的一样 | PASS | v2 |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | SKIP | 尚未执行组织工作区启动步骤 |
