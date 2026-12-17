# 回退与分叉对话

「回到这里」「编辑并重发」「从这条回复分叉」对所有执行者的任务都可用（终端会话和插件发起的任务除外）。

## Index

Index 的事件日志在本机，Alcove 直接截取日志开一个新会话（`internal/app/chat_branch.go`）。

## 其他执行者（Claude Code、Codex、Pi、dsh 等）

Alcove 不掌握它们背后 Agent 的会话，所以回退和分叉都是「开一个新会话接替」：回退时新会话顶替原任务的位置（新 id，原记录、子任务、置顶等跟过去），分叉时新任务和原任务并存。窗口里看到的对话是 Alcove 自己存的记录，截在同一行。实现在 `internal/app/chat_agent.go`。

新会话按下面的顺序拿到上下文：

1. **执行者自己分叉**：Alcove 调运行时协议的可选方法 `session/fork`：

   ```json
   {"sessionId": "<原会话>", "newSessionId": "<新会话>", "keepTurns": 2, "dropTurns": 1}
   ```

   `keepTurns` 是保留的轮数（按用户发出的消息数），`dropTurns` 是丢掉的轮数。成功时回 `{"agentSessionId": "..."}`，Alcove 记到任务的 `agentSession`。各适配层的对应做法：

   - Claude Agent SDK：`resume` 设为原 Agent 会话，`forkSession: true`，`resumeSessionAt` 设为第 `keepTurns` 轮最后一条记录的 uuid；新会话 id 在 `system`/`init` 消息里。
   - Codex app-server：`thread/fork`，`lastTurnId` 设为第 `keepTurns` 轮的 id；新线程 id 是 `result.thread.id`。（`thread/rollback` 在新版已移除。）
   - Pi（`--mode rpc`）：`fork`，`entryId` 设为丢掉的第一条用户消息。

2. **重建**：方法不存在（`-32601`）或失败时，Alcove 开一个空的新会话，把截至该处的对话整理成文字，存在任务旁边（`tasks.Store.SaveSeed`），随这个任务发出的第一条消息一起交给执行者（`agents.WithRebuild`），之后删掉。任务标记 `rebuilt`，界面上写明这是重建的会话；窗口里那条消息只显示用户自己写的部分。

## 文件

复用 `internal/core/chatcheckpoint`：每次发消息前给任务目录拍快照，快照 id 和消息文字按顺序记在任务旁边（`tasks.Store.AddChatMark`），回退时按文字对上要回到的那条消息，预览后还原，和 Index 一样。

## 别的设备上的任务

窗口在控制别的设备时，回退和分叉通过 `remote.task.chat` 交给那台设备执行，只有完全控制权限能用，只读设备、组织工作区不行。那台设备有窗口时由窗口执行（和它的用户自己点一样），没有窗口（`alcove --host`）时由应用执行。这种情况下只回退对话，文件保持原样。
