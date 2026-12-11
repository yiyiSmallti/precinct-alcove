# Bot 沙盒（ADR 0012 B3）：文件、网络白名单、密钥、墙钟上限

darwin/arm64 · 沙盒 seatbelt · 2026-12-11T01:40:34Z

复现：`go test -tags e2e ./e2e -run '^TestBotSandbox$' -count=1 -v`（Linux 需要 bubblewrap 和允许非特权用户命名空间）。经 `app.New` 起的宿主调用 `App.SetBotSecret` 与 `App.Sandboxes.Open/Exec`；网络只用本机回环上的 HTTP/HTTPS 服务，白名单用主机名区分。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 密钥只登记名字 | PASS | [github-token] |
| 打开沙盒 | PASS | sb-d3ae25be7b7a6ef7，home=/private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/data/bots/weekly-report/home |
| 沙盒里的命令能跑 | PASS | sandbox-ok |
| 写 ~/.ssh 被拒 | PASS | exit=1，宿主上探针文件不存在=true，stderr=/bin/sh: /Users/a1/.ssh/alcove-sandbox-probe-8f81ee71a70b: Operation not permitted |
| 列 ~/.ssh 被拒 | PASS | exit=1，stderr=ls: /Users/a1/.ssh: Operation not permitted |
| 读 Alcove 数据目录里别的东西被拒 | PASS | identity.json：exit=1，stderr=cat: /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/data/identity.json: Operation not permitted |
| 写 bot 自己的 home | PASS | note |
| 写主检出（worktree 之外）被拒 | PASS | 宿主上 README.md 未变=true，exit=1，stderr=/bin/sh: /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/repo/README.md: Operation not permitted |
| 在卡片 worktree 里写文件并提交 | PASS | exit=0，宿主上 alcove/card-1：29bccb9 card work；stderr= |
| 白名单内（HTTP，localhost）通过 | PASS | hello from localhost:50586 |
| 白名单内（HTTPS CONNECT，localhost）通过 | PASS | hello from localhost:50587 |
| 白名单外（同一服务的 IP 127.0.0.1）被拒 | PASS | HTTP 403  |
| 白名单外域名（HTTPS 与 HTTP，相似后缀）被拒 | PASS | curl: (56) CONNECT tunnel failed, response 403

403 |
| 绕过代理直连被拒 | PASS | exit=7，服务端收到直连=false，stderr=curl: (7) Failed to connect to 127.0.0.1 port 50586 after 0 ms: Couldn't connect to server |
| 宿主进程的命令行里没有密钥原文 | PASS | ps -axwwo args |
| 密钥在环境变量里 | PASS | len=40
token=«secret:github-token» |
| 结果里只有记号（跨两次写入的值也替换） | PASS | len=40
token=«secret:github-token» / err=«secret:github-token» |
| 流式输出里只有记号 | PASS | len=40
token=«secret:github-token»
err=«secret:github-token» |
| 经沙盒读文件也替换密钥 | PASS | «secret:github-token» |
| 请求不能改写密钥或代理变量 | PASS | 不能设置环境变量 GITHUB_TOKEN |
| 请求不能设置加载器变量（LD_*、DYLD_*） | PASS | 不能设置环境变量 LD_PRELOAD |
| 列目录保留名字里的空格 | PASS | [leak.txt meeting notes.md note.txt notes dir/ .tmp/] <nil> |
| 超过上限的文件读取报错而不是只给尾部 | PASS | /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/data/bots/weekly-report/home/big.txt 超过 1 MiB，不能整个读出 |
| 命令结束时它留在后台的进程一起结束 | PASS | ps 里没有 sleep 62 |
| 单条命令超时被杀、沙盒仍可用 | PASS | 命令超过时限 500ms，已终止 |
| 关闭沙盒 | PASS | closed |
| worktree 的 .git 被改指别的仓库时拒绝打开 | PASS | 卡片的 worktree 不可用：worktree 的 .git 不指向这个仓库 |
| 宿主的 git 操作不跟随被改的 .git（不执行其配置里的命令） | PASS | status：worktree /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/wt 的 git 元数据被改过：worktree 的 .git 不指向这个仓库；merge：worktree /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/wt 的 git 元数据被改过：worktree 的 .git 不指向这个仓库；宿主上标记文件不存在=true |
| commondir 被改指别的仓库时拒绝打开、宿主 git 也不跟随 | PASS | open：卡片的 worktree 不可用：worktree 的 commondir 不指向这个仓库；status：worktree /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/wt 的 git 元数据被改过：worktree 的 commondir 不指向这个仓库 |
| worktree 自带 config.worktree 时拒绝打开、宿主 git 也不读它 | PASS | open：卡片的 worktree 不可用：worktree 有自己的 config.worktree，不在宿主上跟随；status：worktree /private/var/folders/gn/wvr5dzpd4hs7hl3v5gh9mcj00000gn/T/ae2705329394/wt 的 git 元数据被改过：worktree 有自己的 config.worktree，不在宿主上跟随 |
| worktree 的 HEAD 被改到别的分支时宿主不替它提交 | PASS | merge：worktree 的 HEAD 不在任务分支 alcove/card-1 上（refs/heads/victim），不替它提交；victim 未变=true |
| 改回后同一卡片能重新打开 | PASS | <nil> |
| 白名单为 * 时 IP 字面量和 localhost 都连不到本机 | PASS | HTTP 502
502 |
| 经上游代理时白名单 * 仍连不到本机（HTTP 与 HTTPS CONNECT，IP 与 localhost） | PASS | HTTP 502 502 000 000；上游收到 0 个请求 |
| 按名字列进白名单的本机服务经上游代理照常可达 | PASS | hello from localhost:50586
hello from localhost:50587；上游收到 2 个请求 |
| 超时被杀 | PASS | 用时 2s，exit=-1 |
| 卡片标失败并写明原因 | PASS | onEnd: failed：超过墙钟上限 2 秒，已终止沙盒里的全部进程 |
| 超时后沙盒里的进程都已结束 | PASS | ps 里没有 sleep 60.73/61.37（用不常见的时长，免得把本机别的 sleep 算进来） |
| 失败后不再接受命令 | PASS | 沙盒已结束：超过墙钟上限 2 秒，已终止沙盒里的全部进程 |
| 运行记录里只有记号、没有密钥原文 | PASS | card-1-sb-d3ae25be7b7a6ef7.jsonl |
| 运行记录写明网络放行与拒绝 | PASS | network 事件 |
| 运行记录写明失败原因 | PASS | end 事件 |
