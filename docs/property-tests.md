# 属性测试：把修过的 bug 变成性质

本文记录 precinct-alcove 至 `origin/main`（a77aa00）为止修过的 bug，以及每个 bug 对应的属性测试，或者没写测试的原因。

## 怎么跑

- Go：用 `pgregory.net/rapid`。测试名是 `TestProp_*`，文件是 `*_prop_test.go`。
  - `go test -race ./internal/...` 会把这些测试一起跑。
  - 想多跑几轮可以加 `-rapid.checks=1000`。
  - 运行时管理器的属性默认只跑 12 轮，因为每轮都要起几个假运行时进程。
- JS：bridge 用 `node:test` 加 fast-check（devDependency），命令是 `cd bridge && npm ci && node --test`。
  - `npm pack` 只打包 `lib/index.js`，所以测试文件不会随包发出去。
- 竞态类的属性用随机调度，并且在 `-race` 下跑：#72 运行时 Stop/Ensure、hostipc 握手与断开、jsonrpc 写、bridge 提前到达的取消、转录写入顺序。
- 失败时 rapid 会在 `testdata/rapid/` 写下复现文件。这些文件不要提交。

## 回退验证

每条属性都做过回退验证，步骤是：

1. 把修复的代码块反向改回去（手工回退）。
2. 确认属性失败，并记下反例。
3. 恢复修复，确认属性重新通过。

下表的“回退验证”列写的是回退后得到的反例。

#73（a77aa00）是压缩合并，main 上没有修复之前的版本。所以它的那一条是按 PR 提交说明手工写出修复前的样子来回退的。

## 已覆盖（在 main 上，写了属性，回退验证通过）

| id | 来源 | 错误行为 | 属性测试 | 回退验证 |
|---|---|---|---|---|
| F01 | ee2742d | 代理 URL 的用户名或密码含 `'` 等字符时，脱敏漏掉 | `internal/netproxy/redact_prop_test.go` `TestProp_RedactProxyUserinfo`；`internal/diag/redact_prop_test.go` `TestProp_DiagRedactsProxyUserinfo` | 是：用户名含 `'` 时没被脱敏 |
| F02 | a3bc946 | 诊断包里经过 JSON 转义的 userinfo（`&` 写成 `&`）没被脱敏 | `internal/diag/redact_prop_test.go` `TestProp_DiagRedactsProxyUserinfo` | 是：密码含 `&` 时 JSON 中的用户名可见 |
| F03 | 9ce66dd | 删除凭据时先写记录、再删钥匙串；钥匙串删除被拒后留下孤儿密钥 | `internal/core/credentials/credentials_prop_test.go` `TestProp_RemoveNeverOrphansKey` | 是：留下孤儿 key |
| F04 | 9ce66dd | macOS/Windows 上工作区包含判断区分大小写 | `internal/core/workspace/within_prop_test.go` `TestProp_WithinCaseInsensitive` | 是：`within("/users","/Users")=false` |
| F05 | c405913 | 写明 DeepSeek 地址时，联网搜索走了 `/v1`，没走 `/anthropic/v1` | `credentials_prop_test.go` `TestProp_SearchEndpointDeepSeek` | 是：结果为 `https://api.deepseek.com/v1` |
| F06 | 16af68b | 转录文件名会冲突，两个任务共用一个文件 | `internal/core/tasks/transcript_prop_test.go` `TestProp_TranscriptPerTask` | 是：两个 id 共用转录 |
| F07 | f7803da | 长任务 id 的文件名超过 255 字节 | `TestProp_TranscriptPerTask`、`TestProp_TranscriptNameShape` | 是：file name too long（229 字节） |
| F08 | 16af68b | 转录并发写，旧快照覆盖新快照 | `internal/shell/shell_prop_test.go` `TestProp_TranscriptWritesNeverGoBack` | 是：写入顺序为 `[2 1]` |
| F09 | 0ef51d6 | 插件设置文件名是命名空间的 hex，命名空间长时写入失败 | `internal/plugins/sidecar/sidecar_prop_test.go` `TestProp_SettingsPerNamespace` | 是：长命名空间写失败 |
| F10 | d33d73b | 保留环境变量只拒绝大写拼法 | `TestProp_CheckEnvRejectsReserved` | 是：接受了 `alcove_bridge_endpoint` |
| F11 | d33d73b | 名为 `policy` 的插件没有 `policy_write` 也能写 policy | `TestProp_PolicyNamespace` | 是 |
| F12 | 7ad5647 | 旧代次边车的崩溃把状态改成 crashed，盖过了 stopped | `TestProp_CrashOnlyForCurrentGeneration` | 是 |
| F13 | 7ad5647 | 钩子环境变量的值含 NUL 也被接受 | `TestProp_CheckEnvRejectsReserved` | 是：接受了 `PRECINCT_GATEWAY_URL="x\x00y"` |
| F14 | 9eb5006 | 预发布版本按 npm 规则不该满足的范围，也判为满足（含连字符的范围放行一切预发布版本） | `internal/plugins/pkg/pkg_prop_test.go` `TestProp_SatisfiesNpmPrerelease` | 是：`Satisfies("0.2.2-rc.1","0.2.1 - 1.5.0")=true` |
| F15 | 430f179 | 包名接受 Win32 设备名（con、com1 等）和结尾的点 | `TestProp_ValidNameSafeAndUnreserved` | 是：接受了 `con` |
| F16 | 0035444 | inbox、settings、task-grants.json 未被保留，插件可以用作包名 | `TestProp_ValidNameSafeAndUnreserved` | 是：接受了 `inbox` |
| F17 | a7bc009 | 存档名 `@foo/bar` 与 `foo__bar` 互相覆盖 | `internal/plugins/host/storename_prop_test.go` `TestProp_StoreNameDistinct` | 是：两者都是 `foo__bar-0.0.1.tgz` |
| F18 | bf94b49 | 压缩摘要的迟到片段重复追加或多出一条压缩；重试的调用接在失败调用后面写 | `internal/runtime/events/events_prop_test.go` `TestProp_CompactionLateAndRetriedDeltas` | 是：两处分别回退都失败 |
| F19 | bf94b49 | DSML 修复误伤作为正文写下的 DSML | `bridge/lib/index.prop.test.js` `TestProp_WellFormedDsmlIsLeftAlone` | 是：完整的 function_calls 被改写 |
| F20 | e63d2b7 | DSML 泄漏让第一个参数吞掉其余参数 | `bridge/lib/index.prop.test.js` `TestProp_LeakedParametersAreRestored` | 是：没有修复 |
| F21 | 20dfb72 | 定稿消息中没流式过的块排在了已流式的块后面 | `events_prop_test.go` `TestProp_FinalMessageBlockOrder` | 是：tool 排到了 text 之前 |
| F22 | cce1efe (#72) | Ensure 返回正在关闭的进程；启动中途来的 Stop 被吞掉，Ensure 仍返回将被停掉的进程 | `internal/runtime/manager_prop_test.go` `TestProp_EnsureNeverReturnsStoppedRuntime`（-race，假运行时） | 是：A、B 两处分别回退都失败 |
| F23 | 798eb99 | Stop 不等在途启动，返回后仍有运行时在跑 | 同上 | 是 |
| F24 | 78f4403 | 复用了已退出、但 watch 尚未剔除的运行时 | 同上（crash-then-ensure） | 是 |
| F25 | 03dd97c | dsh 运行时的 Key 带 `Kind:"dsh"`，与 `Key{Profile,Cwd}` 不相等 | 同上（每步检查 Keys） | 是 |
| F26 | ebb5306 | 对端不读时，jsonrpc 写会超过 ctx 期限一直阻塞 | `internal/jsonrpc/conn_prop_test.go` `TestProp_WritesHonourContextAndWriterExits` | 是：2 秒后仍阻塞 |
| F27 | 2a6e686 | 连接关闭后写协程不退出 | 同上 | 是：goroutine 多出 1 个 |
| F28 | 2a6e686 | hostipc 请求的 ctx 比连接活得久 | `internal/hostipc/hostipc_prop_test.go` `TestProp_NoAttachmentOutlivesItsConnection` | 是 |
| F29 | cda4871 | 断开后仍在进行的 hello 把死连接登记为附着 | 同上 | 是：shared 中残留 attachment |
| F30 | ebb5306 | 先于请求到达的 request.cancel 被丢掉，卡片一直开着 | `internal/runtime/bridge_prop_test.go` `TestProp_CancelReachesRequestInAnyOrder` | 是 |
| F31 | 5e17967 | 同名选项都保存成第一个选项的值 | `shell_prop_test.go` `TestProp_OptionLabelsRoundTrip` | 是 |
| F32 | 4548c28 | 不同插件的同 id 任务共用一个会话 | `internal/app/app_prop_test.go` `TestProp_TaskSessionIDPerPlugin` | 是：结果为 `task-1` |
| F33 | bebafe0 | `x:y` 与 `x_y` 共用 inbox 文件 | `TestProp_InboxFilePerPlugin` | 是 |
| F34 | c82c3f0 | 版本清理只在原始 JSON 文本里找路径，转义后的 Windows 路径找不到，仍在用的版本可能被删 | `TestProp_MCPConfigValuesDecoded` | 是 |
| F35 | fbf3a80 | 带命名空间的模型 id 查不到同一模型更大的窗口 | `internal/core/catalog/catalog_prop_test.go` `TestProp_MaxIsWidestOverBareID` | 是 |
| F36 | 2dadadc | 诊断包导出完整的审批与提问日志（含对话内容） | `TestProp_DecisionsSummaryHoldsNoConversation` | 是 |
| F37 | a77aa00（#73 的 fix 提交） | 中继读控制行没有限长，没有换行的大包会耗尽内存 | `internal/mesh/relay/relay_prop_test.go` `TestProp_ControlLineBounded` | 是（手工写出修复前的样子来回退）：读了整行 |

## 新发现的 bug

这三条属性在未修改的 main 上就会失败。测试保留在代码里，并用 `t.Skip("NEW BUG: …")` 跳过。

| id | 位置 | 问题 | 测试 | 反例 |
|---|---|---|---|---|
| NB1 | `internal/core/tasks/tasks.go` `safe` | 转录文件名保留字母原有的大小写。在大小写不敏感的文件系统（macOS/Windows）上，id 只差大小写的两个任务共用一个转录 | `transcript_prop_test.go` `TestProp_TranscriptNamesCaseInsensitive` | id `"A"` 与 `"a"` |
| NB2 | `internal/hostipc/hostipc.go` `hello` 第 289 行 / `serveConn` 第 201 行 | hello 释放锁之后才调 `OnAttach`。在这个间隙里，断开处理可能先调 `OnDetach`，handler 看到的顺序变成先 detach 后 attach。目前两个 handler 的 OnAttach 都是空的，所以暂时没有可见后果 | `hostipc_prop_test.go` `TestProp_DetachNeverPrecedesAttach` | 客户端发 hello 后立即断开；在 `-race -rapid.checks=300` 下约 3000 次出现 2 次，回调顺序为 `detach rt2 0x…` 再 `attach rt2 0x…` |
| NB3 | `internal/shell/declarative.go` `optionLabels` | 插件自己的标签恰好写成 `<标签>（<值>）` 时，去重后出现两个相同的标签，提交时保存了错误的值 | `shell_prop_test.go` `TestProp_OptionLabelsRoundTripAnyLabel` | 选项 `{x,"B"} {y,"B"} {z,"B（x）"}` 生成标签 `B（x） B（y） B（x）`，选第三项时保存成 `x` |

## 在 main 上但没写属性的修复

| id | 来源 | 错误行为 | 原因 |
|---|---|---|---|
| U01 | cce1efe（app 部分） | openRuntime 在工作区接管或释放期间返回旧运行时 | 要 App 全量装配加真实的 LaunchHook 与运行时；属性层没有可替换的接缝。e2e `runtime_stop_race_test.go` 只测到 Manager 这一层，app 的 wsEpoch 部分没有测试 |
| U02 | bdc099e、0b32fe9、08c35c2、d7152db、38cca17 | 预览标注：在途、已确认摘要、旧快照复活、交接、不在 preview.mu 内查插件 | `SyncPins`/`StageWorkspacePins` 要求 owner 在线（Bridge.Attached、边车或插件记录），并要求真实的文件哈希；不改生产代码造不出这些状态。由 e2e `cross_runtime_pins_test.go` 覆盖 |
| U03 | c82c3f0（其余部分） | MCP 配置并发写共用临时文件；pins.sync 缺字段被当作空快照；边车就绪不唤醒预览 | 要插件宿主、工作区、边车同时在线（`workspaceCall`、`pluginMCPConfig` 依赖 App.Plugins/Workspaces） |
| U04 | 6268232 | 超大未跟踪文件整个读进内存 | 只改了内存占用，结果不变；属性观察不到，除非测内存 |
| U05 | 349f56f、f43e555、3ea54f4 | ADE 任务面板、队列、共享 worktree、执行权限 | 要 git worktree 加本机/组织执行者运行时；属于 App 流程 |
| U06 | 9ce6671 | 卸载后写回会话视图；边车断开后任务确认未撤回；移动任务文件夹时没校验启动目录 | 要边车进程与 App |
| U07 | 3561199、4e2a2b2、780189c | 设置、凭据或技能目录变化后，空闲运行时没有重启 | 要真实运行时与 App |
| U08 | fbf3a80（其余部分） | 安装记录回滚、依赖复查、旧模型迁移、接管中不可关闭 | 安装与回滚需要 dsh plugin add/remove；其余是 UI 流程 |
| U09 | bebafe0（锁的部分）、4548c28（其余部分） | 重建商店 profile 时重入插件宿主的锁；启动失败重试；重启后补发输入；重建前停边车 | 插件宿主加 dsh 加边车 |
| U10 | 14bb847、08dc155、f65d22f | 组织工作区的 attach/detach 串行化、所有者校验 | 要边车加运行时 |
| U11 | 63136b9、afa4f64 | 工作区事件按运行时配对、按序送达；卸载时停在途启动；删除 profile 的顺序 | App 加边车 |
| U12 | 75bbff2、4b77750、e8d7120 | 安装绑定同一快照、拒绝手装副本、回滚失败的 profile | 宿主安装流程依赖 dsh CLI |
| U13 | a124299 | ui.update 要等握手注册完 ready 的贡献 | 要真实边车进程握手 |
| U14 | 8f81179、2dadadc（其余部分）、c405913（UI 部分） | 已装版本单独记录；凭据库读不到时不导出；二次启动的链接转发；设置切换时带回已清空的值 | 分别属于 UI 状态或 cmd/main 流程；本轮未写 |
| U15 | a77aa00 中 #73 的其余修复 | SecureConn.Close、广播队列、VerifyClaimOwnership、握手 ctx、ServerAuth 透传 ProofToken、中继顶号、EnsureKey、switchGen 等 | 本轮只写了中继 readLine；其余没有修复前的版本，回退只能按说明手写，本轮未做 |
| W01 | bbbb623、97b7071（#16） | Windows：KillTree、job object | 只在 Windows 上有，Linux 跑不了 |
| W02 | f03c254 | Windows：git core.longpaths；删除 worktree 前停掉其中的运行时 | 主要依赖 Windows 行为，Linux 跑不了 |

## 不算可测的修复（文档、CI、打包、e2e 稳定性、配置）

| 来源 | 原因 |
|---|---|
| 582ab8a | 测试清理时序（等 inbox 保存完再删目录） |
| 76a3931、29e7dca | e2e TestStreaming 阈值 |
| d908e7c、1167df5（e2e 部分） | 测试 socket 和工作目录路径长度 |
| e9c9e2b、d7f7be5、f1a93c8、cae2a6b、f8823e5、fdbb68e、748402d、d0c061f、5161f5e、53154aa | e2e 用例调整 |
| 279dfb5 | 测试跳过条件 |
| 59ad1e1 | 首次冷启动超时（配置） |
| 3ef4b92/89ad1e0 | 信任内置密钥（配置） |
| 78d6def、e3cb154、71a1850 | 打包 |
| ed85a93、2eec427、a94f97a、bc9b316 | 整链脚本 |
| b00cb0f、968c43e | gofmt |
| f77df01 | 报错里带上 stderr（诊断信息改进，不是错误行为） |
| 0035444（e2e 部分） | e2e 在没有 Index 时的处理 |

## 不在 main 上（跳过）

| 来源 | 分支 | 内容 |
|---|---|---|
| 10e3cda | origin/feat/legacy-dsh-seed | 同名 socket 的旧监听关闭时删掉新监听的文件（main 上 `hostipc_unix.go` 仍是 Go 默认的 unlink-on-close） |
| 0734867 | origin/feat/standalone-p4 | runtime.ensure 按路由代次与只读策略重建 Index |
| b1eff39 | origin/feat/standalone-p4 | 插件运行时默认 Index 等（feat，内含修复） |
| dcb7e65、689ccd9 | origin/feat/standalone-p4 | 测试调整 |
| 111be62 | origin/fix/runtime-stop-ensure-race | #72 的分支副本；main 上对应的是 cce1efe（F22） |
