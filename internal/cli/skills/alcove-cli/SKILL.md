---
name: alcove-cli
description: 用 alcove 命令操作 Alcove：开会话和终端、读写终端、给别的 agent 发消息、建独立工作树、开文件、管理自动化和 Bot，以及给自己所在的会话报进度。用户说「在 Alcove 里开一个…」「让 codex / claude 去做…」「看看那个终端」「建个工作树」「交给另一个 agent」时使用。交出去还要等它汇报、要拆给几个 agent 并行做时，用 orchestration 技能。
---

<!-- alcove-bundled-skill -->

# alcove 命令行

这里只是入口，完整说明由正在用的 Alcove 打印，保证和它的版本一致。

## 选哪个命令

环境变量 `ALCOVE_CLI_COMMAND` 有值就用它的值（路径里有空格时加引号；在 PowerShell 里写成 `& $env:ALCOVE_CLI_COMMAND`），否则用 `alcove`。选定后一直用同一个。下文写作 `ALCOVE`，执行时换成实际命令。

它跑不起来时，把报错原样告诉用户，不要换别的程序代替。

## 先读说明

```text
ALCOVE skills get alcove-cli
```

做较长的任务时，每进入新的一步用 `ALCOVE task note "<一句话>" --stage <阶段>` 给自己的会话留一句进度，用户在侧栏和看板上能看到。

说明里没写到的命令用 `ALCOVE --help` 和 `ALCOVE <命令> --help` 查，或用 `ALCOVE agent-context --json` 取机器可读的规格。

- `runtime_unavailable`：Alcove 正忙或在重启，等几秒再试。确实没运行、或用户要求时才用 `ALCOVE open`。
- `runtime_access_denied`：你的沙箱挡住了连接，申请放行后重试同一条命令，不要重启 Alcove。
