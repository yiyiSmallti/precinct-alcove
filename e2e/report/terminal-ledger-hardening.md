# 会话台账与终端会话加固（B 组）e2e 报告

2026-12-09，本机（10 核，重活经共享锁串行），基于 main c5498c5。每条问题先写出复现它的 e2e，在修复前的基线上运行确认失败，修复后通过。

| 问题 | e2e | 修复前 → 修复后 |
|---|---|---|
| 4 窗口崩溃后重开 | `TestWindowReopensTranscriptTailAfterCrash`（internal/shell） | 通过 → 通过：main 上没有窗口终端写台账的路径，未复现，只留验证用例 |
| 8 常驻宿主停机 | `TestHostShutdownDrainsAcceptedTerminalApproval`（internal/app） | 失败 → 通过：已接受的审批写入阻塞 5.3 秒期间边车保持运行，写完才停 |
| 13 同名工具的审批 | `TestWindowTerminalApprovalCorrelatesResults`（internal/shell） | 失败 → 通过：按工具调用 ID 对应结果，不再两笔都记成拒绝 |
| 14 Codex 转录绑定 | `TestCodexTranscriptWaitsForIdentity`（internal/termsess）、`TestHostCodexTranscriptUsesHookIdentity`（internal/app） | 失败 → 通过：同目录多个候选时等会话身份，按身份绑定 |
| 17 索引保存失败后重试 | `TestLedgerRetriesAfterIndexSaveFailure`（internal/sessexport） | 失败 → 通过：seq 从 `[1,2,2]` 变为 `[1,2,3]` |
| 18 `sessions.read` 分页 | `TestSessionsReadHonorsManifestBoundary`（internal/app） | 失败 → 通过：清单与事件页同一快照，不越过 lastSeq |

S7（被杀后继续时结束旧会话）依赖 alcove#154 才有的窗口终端台账代码，#154 合并、本分支合入 main 后补。

## 复现

```
go test -p 2 -tags e2e -count=1 ./internal/shell/ ./internal/app/ ./internal/termsess/ ./internal/sessexport/ -v -run "TestWindowReopensTranscriptTailAfterCrash|TestHostShutdownDrainsAcceptedTerminalApproval|TestWindowTerminalApprovalCorrelatesResults|TestCodexTranscriptWaitsForIdentity|TestHostCodexTranscriptUsesHookIdentity|TestLedgerRetriesAfterIndexSaveFailure|TestSessionsReadHonorsManifestBoundary"
```

## 结果

- 上面 7 条全部 PASS。
- 四个包的 e2e 全跑：shell 185s、app 77s、termsess、sessexport 均 ok。
- `go build ./...`、`go vet ./...`、`go vet -tags e2e ./internal/... ./e2e/...` 通过。
