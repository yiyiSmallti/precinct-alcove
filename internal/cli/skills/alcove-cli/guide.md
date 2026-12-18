# alcove 命令行说明

`ALCOVE` 代表你选定的命令。除了 `skills get`，都建议加 `--json`：成功是 `{"ok":true,"result":…}`，失败是 `{"ok":false,"error":{"code","message","next"}}`，`next` 写明接下来怎么办。退出码 0 成功，1 被拒绝或失败，2 命令写错。

长文字不要塞进命令行：带「也可用 --xxx-file」的选项可以写文件路径，或写 `-` 从标准输入读。

## 看清楚在哪里

```text
ALCOVE status --json
ALCOVE workspace current --json
ALCOVE worktree current --json
```

不写 `--workspace` 就按当前目录判断。工作区可以写 ID、名称或文件夹路径。

## 会话

```text
ALCOVE task list --json
ALCOVE task create --agent codex --prompt "<要做什么>" --worktree new --name fix-login --json
ALCOVE task read --task <会话 ID> --limit 10
ALCOVE task send --task <会话 ID> --text "<消息>" --json
ALCOVE task wait --task <会话 ID> --timeout-ms 600000 --json
ALCOVE task stop --task <会话 ID> --json
```

`task wait` 返回的 `state`：`idle` 停下来了，`waiting` 在等用户批准或回答（只有用户能处理），`exited` 程序退出了，`timedOut: true` 是还没停。

`task create` 是交出去就不管。要它回来汇报结果，用 orchestration 技能。

## 报进度

```text
ALCOVE task note "<一句话，现在做到哪里>" --stage <阶段> --json
```

写的是你自己所在的会话：用户在侧栏和看板上看到最新的一句和时间。新的一句替换旧的，下一轮开始时清掉。最多 200 字，只写一行；`--stage` 最多 20 字，例如 `调研`、`写代码`、`测试`。做较长的任务时，每进入新的一步写一句，不要每个小动作都写。

## 终端

```text
ALCOVE terminal open --title 开发服务器 --text "npm run dev" --json
ALCOVE terminal read --terminal <ID> --lines 80
ALCOVE terminal send --terminal <ID> --text "q" --enter --json
ALCOVE terminal send --terminal <ID> --interrupt --json
ALCOVE terminal wait --terminal <ID> --for exit --json
ALCOVE terminal close --terminal <ID> --json
```

终端会话同时也是会话，`task read` 能读它的对话。不要往别的 agent 的终端里硬打字，用 `task send` 或 `orchestration send`。只关你自己开的终端。

## 工作树

```text
ALCOVE worktree create --name fix-login --base-branch main --agent claude --prompt "<要做什么>" --json
ALCOVE worktree show --worktree fix-login --json
ALCOVE worktree remove --worktree fix-login --yes --json
```

删除会连里面的会话一起移除。有没提交或没合并的改动时会被拒绝；只有用户明确同意丢掉，才加 `--force`。

## 其他

```text
ALCOVE file open <路径>
ALCOVE agent list --json
ALCOVE agent models --agent codex --json
ALCOVE automations list --json
ALCOVE automations create --name 日报 --cron "0 18 * * 1-5" --prompt "<每次做什么>" --json
ALCOVE bot list --json
ALCOVE bot send --bot <ID 或名称> --text "<消息>" --json
```

`open` 和 `file open` 会动用户正在看的窗口，用户要求时才用。需要 `--yes` 的命令会丢东西，先得到用户同意。

## 连接断了

报 `connection_lost` 时先查是否已经生效。要重发，原样再发一次，并加上报错里给的 `--retry-request <ID>`，同一次请求不会执行两遍。
