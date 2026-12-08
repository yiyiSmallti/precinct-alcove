# 会话层 e2e：开层、并行、冲突、写入权、重启、清理、退回、组织清除（ADR 0015 第 1 期，验收 1–10、13）

Alcove · darwin/arm64 · layerfs layerfs 2.0.0 · 2026-12-08T11:58:54Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 1 开层：执行者工作目录是挂载目录，改两个文件一轮结束后出现在工作区文件夹 | PASS | cwd=/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1086572696/data/layers/t1；mount=/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1086572696/data/layers/t1；事件=map[files:[a.txt new/one.txt] kind:merge result:merged]；文件夹清单：a.txt=3257e892 b.txt=321c7d26 big.bin=5a7a7380 doc.md=7a3e3bc1 line.txt=611f08a8 new/one.txt=400bac36 |
| 1 开层：再开一个会话层不随文件夹大小增长 | PASS | 文件夹含 24 MiB 文件；第一个层后存储 25960931 字节，第二个层后 26043097 字节（+82166） |
| 2 并行：两个任务同时结束、各改不同文件，两份改动都在文件夹里 | PASS | a.txt=7aa6fd9d b.txt=2180573c big.bin=5a7a7380 doc.md=7a3e3bc1 line.txt=611f08a8 new/one.txt=400bac36 |
| 2 并行：同一 Markdown 的不同段落，逐行合并成功 | PASS | 事件 merged / merged |
| 2 并行：同一行、同时结束，先合回的留在文件夹，后一个出冲突卡；两次合并的 main 先后两个版本 | PASS | main 合并前 32041eab0d89；t1 合回后 32f4368f1f80；t2 出冲突时 32f4368f1f80 |
| 3 冲突：同一行，选「留工作区的」后文件夹不变，会话层跟上，合回继续 | PASS | 冲突 [{/line.txt content}] |
| 3 冲突：同一个 docx，冲突时文件夹留先合回的；选「用会话的」后文件夹换成会话的 | PASS | 冲突 [{/报告.docx binary}] |
| 3 冲突：选「两份都留」，工作区的留在原处，旁边多出「名字.会话修改-…」 | PASS | line.会话修改-20261208-035901.txt |
| 4 用户同时改：一轮进行中用户在文件夹里改另一段、新建文件，合回后都保留 | PASS | a.txt=7aa6fd9d b.txt=2180573c big.bin=5a7a7380 doc.md=93f13194 line.txt=1ef16549 line.会话修改-20261208-035901.txt=78bf007e new/one.txt=400bac36 报告.docx=98a4eeb7 用户新建.txt=7be8ee4b |
| 4 用户同时改：下一轮开始时，用户的改动已带进会话层 | PASS |  |
| 2 合回：会话把目录换成同名文件、把文件换成同名目录，合回后文件夹一致 | PASS | 事件 map[files:[笔记/一.txt 资料 资料/旧.txt 笔记] kind:merge result:merged] |
| 2 合回：会话新建的目录在工作区里被换成指向外面的符号链接，合回拒绝写，外面没有文件 | PASS | 路径经符号链接指到工作区文件夹外面，不写：新目录/新.txt |
| 6 本机 Codex（workspace-write 沙盒，工作目录是挂载）写工作区绝对路径被拒，写挂载目录可以 | PASS | sh: /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae1086572696/personal/沙盒逃逸.txt: Operation not permitted |
| 6 托管 Codex 沙盒 | SKIP | 托管 Codex 由 Index 起，本机 e2e 不带它；托管执行者的工作目录同样是挂载目录（见 1） |
| 9 退回（Windows）：不开层，执行者在工作区文件夹里跑，界面说明原因 | PASS | Windows 上暂不支持会话层 |
| 9 退回（超过上限）：不开层，执行者在工作区文件夹里跑，界面说明原因 | PASS | 会话层开不了：文件夹超过会话层的上限（2 个文件、0 MiB） |
| 9 退回（layerfs 起不来）：不开层，执行者在工作区文件夹里跑，界面说明原因 | PASS | 会话层开不了：layerfs home init: Exec: exit 1:  |
| 9 没带 LayerFS 的 Alcove（2.0.0 之前的版本）：不开层，也不提示，照旧在文件夹里跑 | PASS |  |
| 10 git 仓库不变：git 工作区的任务不开会话层、没有退回提示 | PASS |  |
| 7 重启：一轮进行中退出 Alcove，会话层还在；重开后继续，没合回的改动照常合回 | PASS | a.txt=7aa6fd9d b.txt=2180573c big.bin=5a7a7380 doc.md=93f13194 line.txt=1ef16549 line.会话修改-20261208-035901.txt=78bf007e new/one.txt=400bac36 报告.docx=98a4eeb7 新目录/新.txt=30314754 用户新建.txt=7be8ee4b 用户第二次.txt=2c58c2f1 笔记/一.txt=623a5abc 资料=071a8026 重启前.txt=90088c02 重启后.txt=a9180316 |
| 7 守护进程被杀（一轮进行中 + 2s 检查点）：死挂载强制卸掉、死进程挂载持有者释放、store compact 成功，已提交的轮和检查点改动都在并能合回 | PASS | 检查点提交 324ab4b12bf4 → 1226fc98aecd；一轮进行中 kill -9 layerfs-daemon [33717]；无死进程持有者；store compact 成功 |
| 8 清理：有没合回的改动时删除被拒；丢弃删除后挂载和分支都没了；store compact 后空间回收 | PASS | 拒绝：这个会话有没合回的改动；存储 写前 26333959 → 写后 60389079 → 删除并 compact 后 26233041 字节 |
| 5 没有写入权：组织工作区的任务照常能写，工作区文件夹不变，顶栏「等写入权」 | PASS | 事件 map[holder:另一台 Mac kind:merge result:waiting] |
| 5 没有写入权：终端会话也能写 | SKIP | 终端会话（ADR 0014）还没进 main；接缝是 App.LayerTurnEnded 和 OnPurgeSessions |
| 5 没有写入权：拿到写入权后插件调 layers.flush，排队的改动合回文件夹 | PASS | layers.flush → {"merged":1} |
| 5 没有写入权：只删了文件的一轮在等写入权时，会话的 diff 列出这次删除，文件夹不动 | PASS | 待删.md → deleted |
| 3 冲突卡在没有写入权时：「用会话的」被拒、文件夹不变；「两份都留」只记进会话层，合回等写入权 | PASS |  |
| 3/5 拿回写入权后 layers.flush：删除和「两份都留」的会话版本一起合回文件夹 | PASS | layers.flush → {"merged":2} |
| 9 退回：没开成层的任务回到文件夹的先进先出队列，一个跑完下一个才开始 | PASS | q2 比 q1 晚 2569 ms；会话层开不了：文件夹超过会话层的上限（1 个文件、0 MiB） |
| 5 新 revision 的 parent 是对方最后提交的 revision | SKIP | 要真 Cloister 和第二个 Alcove 实例：在 precinct-dovetail 的 Cloister e2e 里核对（拉取后再 layers.flush，再同步） |
| 13 组织清除：一个会话在跑、一个有没合回的改动时插件调 layers.purge；都停了，挂载、layerfs-org/<id>、layers-org/<id> 都删，个人的 layerfs 不受影响 | PASS | layers.purge → {} |
| 13 组织清除：工作区文件夹被删 | SKIP | 删文件夹是 Cloister 的 removeDirs（precinct-dovetail 同名分支），宿主这边不删用户文件夹 |
| 13 组织清除：插件没调完 layers.purge 就没了，workspace.detach 时宿主补清 | PASS |  |
| 13 组织清除：密钥过了 not_after 时组织会话层不挂载，插件删文件夹前 layers.purge 照常成功 | PASS | workspace org-ws3 belongs to @precinct/alcove-e2e, and it is blocked: 工作区密钥已过期 |
