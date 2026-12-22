# Alcove 编排说明

`ALCOVE` 代表你选定的命令，选项都建议加 `--json`。

一次**运行**里有若干**任务**，任务之间可以有前置。派一个执行者做任务叫一次**派发**。执行者是独立的会话，看不到你的对话，只看到任务说明。

收到的任务说明里有「派发 ID」，你就是执行者：照说明里的命令做，只看最后一节。

## 主控：直接派一个

```text
ALCOVE orchestration worker-start --spec "<完整的任务说明>" --agent codex --json
```

没有运行时会自动建一个并绑定你。记下返回的 `dispatch.id` 和 `task.id`。`state` 是 `queued` 时，`reason` 写明在等什么，轮到了会自动开始。

说明要写全：目标、涉及哪些文件、不要动什么、做完怎么验证、要汇报什么。它看不到你知道的东西。

- `--agent`：`ALCOVE agent list` 里有的。用户点了名就用那个，没点名就不写。
- `--model`、`--effort`：用户要求时才写，可选值见 `ALCOVE agent models --agent <agent>`。
- `--worktree current`（默认）和你在同一个文件夹。几个执行者会同时改文件时，每个都用 `--worktree new --name <名称>`。新工作树里没有你还没提交的改动。

## 主控：几个任务有先后

```text
ALCOVE orchestration run-create --objective "<这次要达到什么>" --json
ALCOVE orchestration task-create --title 接口 --spec-file api.md --json
ALCOVE orchestration task-create --title 界面 --spec-file ui.md --deps <接口的任务 ID> --json
ALCOVE orchestration task-list --ready --json
ALCOVE orchestration worker-start --task <任务 ID> --agent claude --worktree new --name ui --json
```

前置没完成也可以先派，它会排队，前置一完成就自动开始，前置的结果会写进它的说明。

## 主控：等结果

派完就结束这一轮，不要循环查询。执行者汇报、提问或中断时，你会被叫醒，然后：

```text
ALCOVE orchestration check
```

读过的消息不会再出现，要逐条处理：

- `worker_done`：做完了。核对结果再往下走，需要时用 `worker-read --dispatch <ID>` 看过程。`outcome: failed` 是它做不下去。
- `decision_gate`：它在问你。能定就答复，定不了先问用户：`ALCOVE orchestration reply --id <消息 ID> --body "<答复>"`。
- `escalation`：它卡住、停下没汇报，或程序退出了。看 `worker-show` 再决定发消息让它继续、停掉还是再派。写着「等用户处理」的，只有用户能在 Alcove 里点；消息里给了 `worker-approve` 时，你确认它安全、在任务范围内，才可以允许这一次。超出任务范围的，用 `worker-deny --dispatch <ID> --request <请求 ID> --reason "<为什么不行、该怎么做>"` 拒绝，执行者会收到理由。

你不是从 Alcove 里启动的（例如外面的终端）就叫不醒，要自己等：`ALCOVE orchestration check --wait --timeout-ms 600000`。

做完的执行者约 2 分钟后自动关掉终端，对话还在。给它发消息会重新打开：`ALCOVE orchestration send --to dispatch:<ID> --subject "<还要做什么>"`。

全部做完，汇总结果告诉用户。合并工作树、删除工作树要用户同意。

## 主控：需要用户拍板

```text
ALCOVE orchestration gate-create --task <任务 ID> --question "<要决定什么>" --options "方案 A,方案 B" --json
```

任务在得到答复前不会派发，已经在排队的派发也会等。执行者已经开工的任务不能再设，先 `worker-stop` 停掉它。用户在 Alcove 的「待处理」里直接选，你会被叫醒；用户在对话里告诉你的，用 `gate-resolve --id <ID> --resolution "<决定>"` 记下。

## 主控：调整先后

```text
ALCOVE orchestration task-depend --task <任务 ID> --on <前置任务 ID>
ALCOVE orchestration task-undepend --task <任务 ID> --on <前置任务 ID>
ALCOVE orchestration task-graph
```

前置没完成的任务不会派发；已经排队的派发会等前置做完再自动开始。会成环的依赖不加，返回 `dependency_cycle`。前置失败了，先决定是重做它还是用 `task-undepend` 去掉。

## 出问题时

- `worker-stop --dispatch <ID>`：停掉它和它派出的执行者，任务回到就绪。只停你派的。
- 再派：`worker-start --task <ID> --retry-of <上次的派发 ID>`。不写 `--worktree` 就沿用上次的：原来要独立工作树的还在独立工作树里做。停掉或中断的执行者收不到消息，再派后发给新的派发。连续 3 次中途断掉会按失败处理，加 `--retry-of` 也不行，先查明原因，再 `task-update --task <ID> --status ready`。
- `task_dispatched`：已经有人在做，不要重复派。
- `nested_worker_depth_exceeded`：嵌套太深，自己做完这部分。
- 换了会话还想接着管：`run-list` 找到运行，再 `run-use --run <ID>`。

## 执行者

- 只做派给你的任务，做完发一次 `worker_done`，然后停下。结果不好但做完了也是 `succeeded`，把问题写进 `--body`。
- 要决定时用 `ask`，然后结束这一轮，答复来了会叫醒你。主控看不到你本地的提问框。
- 每条命令都带上说明里给的 `--from dispatch:<ID>`。
- 做到新的一步时用 `ALCOVE task note --from dispatch:<ID> "<一句话>" --stage <阶段>` 留一句进度，用户和主控都看得到。
