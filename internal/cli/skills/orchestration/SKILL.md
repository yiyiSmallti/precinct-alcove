---
name: orchestration
description: 在 Alcove 里派执行者干活并收回结果。用户要求把活拆给几个 agent、并行做、指定另一个 agent（例如让 Codex 评审、让 Claude 来做）并要汇报、按依赖顺序安排任务、要设决策门时使用。收到带「任务 ID」「派发 ID」的任务说明、自己就是执行者时也用它。只是交出去不用汇报的，用 alcove-cli 技能。
---

<!-- alcove-bundled-skill -->

# Alcove 编排

这里只是入口，完整说明由正在用的 Alcove 打印，保证和它的版本一致。用户要的是 Alcove 的执行者时，不要用自己的子 agent 代替。

## 选哪个命令

环境变量 `ALCOVE_CLI_COMMAND` 有值就用它的值（路径里有空格时加引号；在 PowerShell 里写成 `& $env:ALCOVE_CLI_COMMAND`），否则用 `alcove`。选定后一直用同一个。下文写作 `ALCOVE`，执行时换成实际命令。

## 先读说明

```text
ALCOVE skills get orchestration
```

- `runtime_unavailable`：Alcove 正忙或在重启，等几秒再试。会改东西的命令先查是否已经生效，再用报错里给的 `--retry-request` 重发。
- `runtime_access_denied`：你的沙箱挡住了连接，申请放行后重试同一条命令。
