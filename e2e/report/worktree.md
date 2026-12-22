# ADE worktree 任务 e2e（ADR 0008 · M6 block 1）

Index · darwin/arm64 · 2026-12-18T12:59:29Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 首次启动 | PASS |  |
| 在 git 仓库上建工作区 | PASS |  |
| 两个任务各自建 worktree（分支 alcove/<task id>） | PASS |  |
| node_modules 是指向真目录的链接、.env 是拷贝、git status 干净 | PASS |  |
| 链接集合不同的两个 worktree 都保持 git status 干净（exclude 取并集） | PASS |  |
| 两个 worktree 任务各起一个进程（并发），进程目录在各自 worktree | PASS |  |
| 两个任务各自在自己的 worktree 写文件，工作区目录不变 | PASS |  |
| 删除普通任务不动工作区共享运行时（同一进程） | PASS |  |
| 重启应用 | PASS |  |
| 重启后任务保留 worktree，运行时在该目录恢复 | PASS |  |
| 合并任务 1：执行者把 hello.txt 提交在自己新开的分支上，合并时宿主先把它接回任务分支（删掉那条分支），文件与合并提交进入工作区 | PASS |  |
| 任务 2 冲突：列出 file.txt 并保留合并现场，手动中止后工作区干净 | PASS |  |
| 删除已合并任务：worktree 与分支移除，真 node_modules 完好 | PASS |  |
| 未合并任务删除被拒（未合并），丢弃改动后删除成功 | PASS |  |
| 非 git 工作区：worktree 任务创建报错 | PASS |  |
| 插件运行时：worktree 进程拿到 7 条 git 可写路径（对象库、本 worktree 的管理目录、packed-refs.lock、任务分支的 ref 与 reflog 及其锁文件，没有整个 refs/heads/alcove）；macOS 上只放开这些路径的沙盒里能在任务分支上提交，建不了别的分支、改不了别的任务的分支；无 worktree 的没有这个变量 | PASS |  |
