# 跨四运行时预览「框选标注」同步 e2e（Alcove + Quire，CONTRACTS §5 / FM-D6）

dsh 0.2.1-rc.5 · Index 0.1.0 · Pi / Codex SDK · Quire 0.2.0 · darwin/arm64 · 2026-12-04T11:35:00Z

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 装配 Alcove 宿主：安装签名版 @precinct/quire@0.2.0 与 bridge@0.1.12，就绪 dsh / Index / Pi / Codex 四套运行时 | PASS |  |
| 初始化个人工作区并挂载 Quire 预览扩展 | PASS |  |
| 生成待审阅 Word 文档（含多章节段落与内嵌配图） | PASS | 软著草稿/文档鉴别材料-审阅稿.docx |
| 冷启动 OpenPreview：按需拉起预览 dsh 并登记 .docx 预览地址，PaneShows 拉住预览进程 | PASS |  |
| 无头 Chrome 打开 Quire 只读预览页并渲染正文与图片 | PASS |  |
| 预览页框选标注与删除同步（FM-P6）：框选 2 处后删 1 处，顶栏计数实时变更为 1 | PASS |  |
| 文档外部修改后追加新标注（FM-P7）：预览原地热更新，当前待发标注共 2 条（改前 1 条 + 改后 1 条） | PASS |  |
| Index 会话跨运行时投递（FM-P3/P4/P5/P7/P8/P9）：精确收到 1 次前置标注、2 张 0600 框选 PNG、改前错位提示准确、预览 dsh 与 Index 并存 | PASS | 2 条标注 → Index |
| Index 发出消息后通知 pins.clear（FM-P1）：Quire 预览页顶栏「待发标注」自动清零 | PASS |  |
| Index 同会话追问不重发旧标注（FM-P5）：第二轮消息零残留标注 | PASS |  |
| dsh 会话防重复消费（FM-P2 / FM-D6）：宿主注入 1 次且跳过 Quire 内部 agent/pre-step，零双倍投递，预览顶栏清零 | PASS | intro=1, note=1 |
| 可选插件运行时（Pi）跨运行时投递：精确收到 1 次框选标注与截图路径，预览顶栏清零 | PASS | 1 条标注 → Pi |
| 发送失败回滚保护与可选插件运行时（Codex）重试送达（FM-P11）：首轮 session/prompt 报错不丢标注、不清顶栏，重试后精确送达 1 次 | PASS | 失败保留 → 重试送达 Codex |
| 超大截图批次防断连保护（FM-P12）：连续框选 7 张 7.2MB 截图（约 67.2MB Base64 > 64MB 帧上限）不掉桥，保留前 3 张原图并对其余 4 条标注附超限说明 | PASS | 7 条标注 / 3 图 + 4 说明 |
| 并发发送预留互斥与在途编辑保留：并发 Stage 零重复领取，PromptText 在途修改同 ID 标注不丢失 | PASS | c2=0, 在途编辑保留 |
| 预览 dsh 断开清理与并发竞态防护（FM-P10）：停止预览运行时后待发标注桶清空，断连后迟到的 SyncPins 零复活 | PASS |  |

## 复现命令

```sh
export PATH="/opt/homebrew/bin:/Users/a1/node-v24.17.0-darwin-arm64/bin:$PATH"
cd /Volumes/OpenClawSSD/Projects/precinct/precinct-alcove-colophon
RT="/Volumes/OpenClawSSD/Projects/precinct/precinct-alcove/resources/darwin-arm64/runtime"
ALCOVE_E2E_NODE="$RT/node" \
ALCOVE_E2E_DSH="$RT/node_modules/@deepseek-ai/dsh/lib/bin.js" \
ALCOVE_E2E_TOOLDIR="$RT/bin" \
ALCOVE_E2E_QUIRE_ROOT="/Volumes/OpenClawSSD/Projects/quire-colophon" \
go test -tags e2e -run TestCrossRuntimePins ./e2e/ -count=1 -v
```
