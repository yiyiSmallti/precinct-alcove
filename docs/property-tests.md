# 属性测试：把修过的 bug 变成性质

本文记录 precinct-alcove 至 `origin/main`（a77aa00）为止修过的 bug，以及每个 bug 对应的属性测试，或者没写测试的原因。

## 怎么跑

- Go：用 `pgregory.net/rapid`。测试名是 `TestProp_*`，文件是 `*_prop_test.go`。
  - `go test -race ./internal/...` 会把这些测试一起跑。
  - 想多跑几轮可以加 `-rapid.checks=1000`。
  - 运行时管理器的属性默认只跑 12 轮，因为每轮都要起几个假运行时进程。
  - 第二轮新增的几条也会起进程，默认轮数同样调低：`TestProp_OpenRuntimeSurvivesOwnerFlips` 25 轮、`TestProp_EnsureFollowsTheLatestSpec` 30 轮、`TestProp_SidecarCallsRightAfterHelloLand` 40 轮、`TestProp_LastDeviceSwitchWins` 等 shell 的设备切换属性 40 轮。显式传 `-rapid.checks` 时按传入的值跑。
- 假进程：`internal/app` 与 `internal/plugins/sidecar` 的测试二进制自己充当假运行时和假边车（`TestMain` 看到 `ALCOVE_PROP_FAKE_RUNTIME` / `ALCOVE_PROP_FAKE_SIDECAR` 时只说协议，不跑测试）。插件安装的属性沿用 `rollback_test.go` 的做法，用一个 `/bin/sh` 脚本冒充 dsh，并能注入故障。这几条只在非 Windows 上编译（`//go:build !windows`）。
- JS：bridge 用 `node:test` 加 fast-check（devDependency），命令是 `cd bridge && npm ci && node --test`。
  - `npm pack` 只打包 `lib/index.js`，所以测试文件不会随包发出去。
- 竞态类的属性用随机调度，并且在 `-race` 下跑：#72 运行时 Stop/Ensure、hostipc 握手与断开、jsonrpc 写、bridge 提前到达的取消、转录写入顺序；第二轮的 mesh 广播与握手取消、设备切换、openRuntime 与接管/释放交错、attach/detach 并发、边车握手后立即调用。
- 失败时 rapid 会在 `testdata/rapid/` 写下复现文件。这些文件不要提交。

## 回退验证

每条属性都做过回退验证，步骤是：

1. 把修复的代码块反向改回去（手工回退）。
2. 确认属性失败，并记下反例。
3. 恢复修复，确认属性重新通过。

下表的“回退验证”列写的是回退后得到的反例。

#73（a77aa00）是压缩合并，main 上没有修复之前的版本。所以它的各条（F37、M01–M14、S01–S07、A01）都是按 PR 提交说明手工写出修复前的样子来回退的。

有几条属性靠随机调度暴露竞态（H01–H03、O01）。回退后运行会失败，但 rapid 缩小反例时复现不了同一调度，报 “flaky test, can not reproduce a failure”。这仍然算失败；表中的反例是用 `-v` 重跑时看到的那一次。

回退没有让属性失败、或者要调大轮数才失败的，表里照实写明，不算“验证通过”。

## 已覆盖（在 main 上，写了属性，回退验证通过）（第一轮）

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

## 第二轮新增（#73 mesh、cce1efe 的 app 部分、预览标注、插件安装与边车、接管、运行时重启）

第二轮新增 24 条 Go 属性，覆盖 44 处修复（下表每行一处，有的属性覆盖多行）。连同第一轮，共 55 条 Go 属性、2 条 JS 属性。

都在 main 上写成属性，回退方法同上。“回退”列写回退后得到的反例；没测出来的写明原因。

### #73（a77aa00）：端到端加密、中继、mesh 管理器、设备身份

| id | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|
| M01 | 握手时服务端把自己的配对令牌（ProofToken）发给尚未认证的客户端 | `internal/mesh/crypto/e2ee_prop_test.go` `TestProp_HandshakeDisclosesNoSecretsAndExchangesAddrs` | 是：client learned the server's pairing token "PAIR-222222222222" before authenticating |
| M02 | 客户端认证帧不带直连地址，地址只单向交换 | 同上 | 是：server saw client addrs [], want [10.0.0.2:29443] |
| M03 | 同账号证明只看有没有 MAC，不校验 HMAC | 同上 | 是：两端 secret 不同（a5…/5a…）却 account verified=true |
| M04 | 收发序号不前进，重放、调换、丢帧不被发现 | `TestProp_FramingRejectsReplayReorderAndTampering`（重放/调换/丢帧/截断/翻转位） | 是：mutation drop 后读到 1 字节，不是所写 32769 字节的前缀 |
| M05 | SecureConn.Close 要拿写锁，被卡住的写阻塞 Close | `TestProp_CloseNeverWaitsForABlockedWriter` | 是：Close blocked behind 1 stalled writer |
| M06 | 中继按 deviceId 顶号时不核对公钥 | `internal/mesh/relay/relay_prop_test.go` `TestProp_DeviceIDStaysWithItsKey` | 是：dev-a 用 key-2 注册成功 |
| M07 | splice 一端结束后不关另一端，对端一直等 | `TestProp_SpliceClosesPeerWhenOneEndExits` | 是：end 1 挂断 3 秒后 end 0 仍在等（数据已收全 764 字节） |
| M08 | relay.Dial 不随 ctx 结束 | `TestProp_DialHonoursContext` | 是：ctx 结束 2 秒后 Dial 仍阻塞 |
| M09 | 吊销后同账号设备仍能加入；吊销名单不落盘；同账号信任不要求已验证的账号证明 | `internal/mesh/manager_prop_test.go` `TestProp_TrustSurvivesRevocationAndRestart`（配对/吊销/重启/同账号/重放，含冒名公钥） | 是，三处分别回退都失败：如 op account on dev-y (revoked=true): admitted=true |
| M10 | 广播通知同步写给每个控制端；队列满时入队阻塞。一个不读的控制端拖住全部 | `TestProp_BroadcastNeverWaitsForAStalledController` | 是，两处：同步写时 2 次广播被阻塞；入队阻塞时 136 次广播被阻塞。后者第一次 50 轮没测出（没抽到超过队列长度的突发），改了生成器后测出，见下方说明 |
| M11 | 出站握手不随 ctx 结束；入站握手在管理器关闭时不断开 | `TestProp_HandshakeHonoursContext` | 是，两处：ctx 结束 2 秒后仍在握手 / 关闭 2 秒后入站握手仍开着 |
| M12 | 向中继注册时带上了完整 AuthClaim，中继只该看到账号摘要 | `TestProp_RelaySeesOnlyTheAccountDigest` | 是：registration carries authClaim |
| M13 | 固定端口被占用时直连监听失败，不回退到随机端口 | `TestProp_FixedPortFallsBack` | 是：bind: address already in use |
| M14 | EnsureKey 在读失败（钥匙串锁住、记录丢失）时重新生成设备密钥，旧身份被换掉 | `internal/core/identity/identity_prop_test.go` `TestProp_DeviceKeyNeverSilentlyReplaced` | 是，两处：start 1/start 3 时 device key replaced。生成器调过两次，见下方说明 |

### #73（a77aa00）：设备镜像与远程控制（shell）与远程凭据（app）

| id | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|
| S01 | 切回本机后，本机任务状态没换回缓存的本地状态 | `internal/shell/devices_prop_test.go` `TestProp_MirrorKeepsLocalAndRemoteApart` | 是：切回后本机任务状态为 ""，应为 "idle" |
| S02 | 远端回合结束后 stopping 没清 | 同上 | 是：remote chat-R1 is stopping but not running |
| S03 | NotifyRuntimeExit 不收敛远端任务 | 同上 | 是：remote chat-R1 running=true, want false |
| S04 | 镜像视图里子代理事件没有按会话归属，侧栏列出子代理会话 | 同上 | 是：mirrored sidebar lists "agent-1" |
| S05 | 被镜像的设备断开后窗口仍持有它的 client | `TestProp_DisconnectDropsTheActiveClient` | 是 |
| S06 | 设备切换结果不核对 switchGen，慢的旧切换覆盖新的点击 | `TestProp_LastDeviceSwitchWins`（真实配对的两台主机，随机放行顺序） | 是：窗口显示 "dev-B"，最后一次点的是本机 "" |
| S07 | 取回的转录覆盖了期间到达的实时事件 | `TestProp_TranscriptFetchKeepsLiveEvents` | 是：live message 1 lost |
| A01 | 远程删除凭据后，默认凭据或联网搜索仍指向它 | `internal/app/remote_prop_test.go` `TestProp_RemoteCredentialRemoveLeavesNoDanglingRefs` | 是，两处：default / web search credential 指向已删除的凭据 |

### cce1efe（#72）的 app 部分

| id | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|
| A02 | openRuntime 遇到 ErrRestarted 直接失败；接管/释放期间可能返回正在停的运行时 | `internal/app/openruntime_prop_test.go` `TestProp_OpenRuntimeSurvivesOwnerFlips`（真实 App 与假运行时，随机时刻 attach+detach） | 部分。回退 ErrRestarted 重试：是，runtime stopped while starting (restarted: true)。回退 wsEpoch 递增、epoch/Stopping 复查：**未测出**，见下方说明 |

### 预览标注（bdc099e、0b32fe9、08c35c2、d7152db、38cca17）与 c82c3f0 的 pins.sync

用真实 App：installed.json 里记两个以 personal 为目标的插件，它们就是工作区标注的在线 owner（`mcpOwner`）。经 `workspaceCall(..., "pins.sync", ...)` 送快照，经 `StageWorkspacePins` 暂存、提交或放弃。

| id | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|
| P01 | 旧快照（rev 更小或重放）覆盖新快照 | `internal/app/pins_prop_test.go` `TestProp_PinsDeliveredOnceAndNeverResurrected` | 是：staged []，应为最新快照里未送出的 [a-p2-v2] |
| P02 | 已送出的标注被旧快照复活，再送一次 | 同上 | 是：a-p1-v1 送出后仍显示，又被暂存 |
| P03 | 在途时再次暂存，同一批标注发两次 | 同上 | 是：在途的 [a-p1-v1 a-p2-v1] 又被暂存 |
| P04 | 提交时丢掉在途期间的编辑 | 同上 | 是：staged []，应为 [a-p2-v1 a-p3-v1] |
| P05 | 确认记录从不修剪，预览删掉后重加的标注永远不再发送 | 同上 | 是：staged []，应为 [a-p1-v2 a-p2-v2] |
| P06 | 交接时丢了原 owner 的确认记录，原 owner 的旧快照让已送出的标注再发一次 | `TestProp_PinHandoverKeepsAcknowledgements`（先交接，再随机交错） | 是：a-p3-v1 送出后又被暂存（30 轮内）。只用随机交错的属性要 2000 轮才测出（第 1084 轮） |
| P07 | pins.sync 缺 rev 或 items 时当成空快照，清掉全部标注 | 两条都查 | 是：`{"rev":2}` 被接受 |

### 插件安装与回滚（沿用 rollback_test.go 的假 dsh）

ADR 0009 第 5 期删除了 dsh profile 安装路径，`install_prop_test.go` 随之删除；下表 I01–I05 只作历史记录。

| id | 来源 | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|---|
| I01 | e8d7120 | add 半途失败的 profile 不在回滚范围内，残留包引用 | `internal/plugins/host/install_prop_test.go` `TestProp_InstallRollsBackOrKeepsAnIncompleteRecord`（随机目标 profile、手装副本、add 半途失败、启动检查失败、remove 失败，再卸载） | 是：w1 仍引用包，记录没写它 |
| I02 | 4b77750 | Install 不拒绝手装副本，回滚会删掉用户自己装的包 | 同上 | 是：store profile 有手装副本时安装成功 |
| I03 | e8d7120 | 不完整的记录也能满足别的包的 requires | 同上 | 是：卸载失败后，不完整的包仍满足 requires |
| I04 | 75bbff2、4b77750 | 卸载不先把记录标为不完整，半途失败后记录仍是完整的 | 同上 | 是：卸载失败后记录 Incomplete=false |
| I05 | b63b5cd（安装链路本身） | 回滚失败时不留不完整记录，残留无处可查 | 同上 | 是：回滚失败后没有任何记录 |

### 边车握手、接管、运行时重启

| id | 来源 | 错误行为（修复前） | 属性测试 | 回退 |
|---|---|---|---|---|
| H01 | a124299 | 边车答完 hello 立刻 ui.update，宿主还没登记 ready 里的贡献，得到 -32030，更新丢失 | `internal/plugins/sidecar/handshake_prop_test.go` `TestProp_SidecarCallsRightAfterHelloLand`（测试二进制充当边车，可多次重启） | 是（调度相关）：process 2: ui.update 得到 -32030 ui contribution "s1" was not registered |
| H02 | bbe4100（边车部分） | 重启后立刻重推的任务先落地，随后被握手的“丢弃上个进程的任务”清掉 | 同上 | 是（调度相关）：面板任务与本进程推送的不一致 |
| H03 | a124299 | shook 在握手前就关闭，等于没等 | 同上 | 是（调度相关）：同 H02 |
| O01 | 08dc155 | attach/detach 不串行，两个插件可以同时以为自己拥有工作区 | `internal/app/owner_prop_test.go` `TestProp_AttachDetachAreLinearizable`（两个插件并发 attach/detach，检查结果能否由某个串行顺序解释） | 是（调度相关）：a 持有期间 b 的 attach 也成功，没有串行顺序能解释 |
| O02 | 08dc155 | 名为 personal 的插件可以成为 owner | 同上 | 是：a plugin named personal attached |
| E01 | 4e2a2b2 | 换凭据（同路由同模型）不重启空闲运行时 | `internal/app/ensure_prop_test.go` `TestProp_EnsureFollowsTheLatestSpec`（每次改一项：凭据、路由、模型、调参、技能目录、MCP 配置、owner） | 是：要的是 c2，拿到的仍是 c1 上的运行时 |
| E02 | 780189c | 插件技能目录变化不重启空闲运行时 | 同上 | 是：要的是技能目录 /skills/2，拿到的运行时没有 |
| E03 | 09d82b9 | 插件 MCP 配置变化不重启空闲运行时 | 同上 | 是（改生成器后）：要的是无 MCP 配置，拿到的仍是 /mcp/1 上的运行时 |
| E04 | 61778bc | owner 变了仍复用旧路由的运行时 | 同上 | 是：要的是 owner 为空，拿到的运行时 owner 仍是 @prop/o |

### 说明：没测出或要调整才测出的回退

- **A02 的 wsEpoch 部分**：只去掉 epoch 与 Stopping 复查、只去掉 Stopping 复查、只去掉 attach/detach 里的 epoch 递增，三种回退在默认轮数下都通过。原因：openRuntime 从 Ensure 返回到复查之间的窗口太窄，外部的 attach/detach 很难恰好落进去；而 Manager 层的 Stop/Ensure 修复（F22）已经让绝大多数交错得到正确结果。要稳定测出，需要一个在 openOnce 返回之后、复查之前停住的钩子，生产代码里没有这个接缝。epoch 递增与保留的 Stopping 复查在可观察结果上是冗余的。
- **M10 入队阻塞**：第一次 50 轮没抽到“超过队列长度的突发 + 一个不读的控制端”。生成器改成小突发与大突发各半之后测出。第二次运行因测试自己在失败路径上等被卡住的广播而超时；修了测试的失败路径（释放所有会话）之后才得到反例。
- **M14 生成器**：最初的生成器允许“记录丢失且这次启动没有钥匙串”。这种情况在 main 上也无法判断该不该保留旧密钥（没有任何地方存着它），属于设计上的不可判定，不是 bug。生成器改成：记录丢失时钥匙串必在。改后两处回退都测出。改之前那次对 M14b 的回退没有测出，日志里作废。
- **P06**：只靠随机交错时，交接这个前提太难抽到，100 轮测不出、2000 轮在第 1084 轮测出。另写了一条以交接开头的属性，默认轮数即可测出。
- **E03**：第一版生成器每次独立抽整套参数，“只改 MCP 配置”太少见，30 轮没测出（E01、E02、E04 测出）。改成每次只改一项之后重跑，见上表。
- **M12 的误报**：最初 subject 生成的是纯数字，偶尔恰好是账号摘要（hex）或公钥（base64）的子串，在 `-race` 全量运行时误报“泄露”。改成带 `-` 的 subject（两种编码里都没有 `-`）后在 `-race -rapid.checks=300` 下连跑 3 次通过，M12 的回退重新验证仍失败。
- **H01–H03、O01**：靠调度暴露，回退后的运行失败，但 rapid 缩小时复现不了同一调度。在 main 上反复跑（边车 3×200 轮、attach/detach 3×500 轮）都通过。

## 新发现的 bug（已修）

这五条属性在修复前的 main 上会失败。五条都已修好，测试去掉了 Skip，修复见下表最后一列。

| id | 位置 | 问题 | 测试 | 反例 | 修复 |
|---|---|---|---|---|---|
| NB1 | `internal/core/tasks/tasks.go` `safe` | 转录文件名保留字母原有的大小写。在大小写不敏感的文件系统（macOS/Windows）上，id 只差大小写的两个任务共用一个转录 | `transcript_prop_test.go` `TestProp_TranscriptNamesCaseInsensitive` | id `"A"` 与 `"a"` | 大写字母也写成 `%XX`；旧名字的转录在第一次用到时搬到新名字，只搬目录项名字完全一致的文件，不会拿走只差大小写的另一个任务的转录（`TestTranscriptMovedFromLegacyName`） |
| NB2 | `internal/hostipc/hostipc.go` `hello` 第 289 行 / `serveConn` 第 201 行 | hello 释放锁之后才调 `OnAttach`。在这个间隙里，断开处理可能先调 `OnDetach`，handler 看到的顺序变成先 detach 后 attach。目前两个 handler 的 OnAttach 都是空的，所以暂时没有可见后果 | `hostipc_prop_test.go` `TestProp_DetachNeverPrecedesAttach` | 客户端发 hello 后立即断开；在 `-race -rapid.checks=300` 下约 3000 次出现 2 次，回调顺序为 `detach rt2 0x…` 再 `attach rt2 0x…` | 断开处理等 `OnAttach` 返回后再调 `OnDetach`；修后 `-race -rapid.checks=300` 连跑 10 次通过 |
| NB3 | `internal/shell/declarative.go` `optionLabels` | 插件自己的标签恰好写成 `<标签>（<值>）` 时，去重后出现两个相同的标签，提交时保存了错误的值 | `shell_prop_test.go` `TestProp_OptionLabelsRoundTripAnyLabel` | 选项 `{x,"B"} {y,"B"} {z,"B（x）"}` 生成标签 `B（x） B（y） B（x）`，选第三项时保存成 `x` | 加值之后仍重复的标签再加序号 `（2）`、`（3）`… |
| NB4 | `internal/app/preview.go` `syncPins` | 标注送出途中收到的快照（不再显示这条标注），在送出确认之后又被重复送来一次（同一个 rev）时，会按那次旧视图把刚记下的确认删掉；之后快照再显示这条标注，就会再发一次 | `pins_prop_test.go` `TestProp_PinHandoverKeepsAcknowledgements`（3000 轮约第 700 轮），`TestRepeatedSnapshotKeepsLaterAcknowledgement` | rev 1 显示 p1，暂存；rev 2 为空；送出；rev 2 再来一次；rev 3 显示 p1 → p1 被第二次暂存 | 每个 bucket 记下收到这个 rev 时的确认序号 `seenAck`；同一个 rev 再来时保留在那之后记下的确认（交接后的 prior 也一样） |
| NB5 | `internal/mesh/crypto/e2ee.go` `readRawFrame` | 帧在长度头之后被截断（正文一个字节都没到）时，读端返回 `io.EOF`，看起来像对端正常关闭，截断不被发现。原属性只在读出全部明文时才检查干净 EOF，漏掉了这种情形（评审指出后放宽断言才测出） | `e2ee_prop_test.go` `TestProp_FramingRejectsReplayReorderAndTampering`（3000 轮约第 380 轮） | 一条 4 字节消息，帧截到只剩 4 字节长度头 → 读出 0 字节，`io.EOF` | 读到长度头之后，正文读不全一律返回 `io.ErrUnexpectedEOF`；只有帧与帧之间结束才是 `io.EOF` |

## 在 main 上但没写属性的修复

现有单元测试里可复用的假对象（第二轮调查）：`internal/plugins/host/rollback_test.go` 有一个冒充 dsh 的 `/bin/sh` 脚本，I01–I05 就是在它上面扩展的。`internal/shell/plugins_test.go` 只替换了发往边车的调用（`fakeCalls`），不起进程。app、shell、sidecar 的单元测试都不起假边车或假运行时；`e2e/fakeplugin`、`e2e/fakeruntime` 只在 `-tags e2e` 下用，要 dsh 和构建好的二进制。所以第二轮在测试文件里自己写了假运行时、假边车（测试二进制经 `TestMain` 充当），没有改生产代码。


| id | 来源 | 错误行为 | 原因 |
|---|---|---|---|
| U01 | cce1efe（app 的 wsEpoch 部分） | openRuntime 在接管或释放期间返回旧运行时 | ErrRestarted 重试已由 A02 覆盖。wsEpoch 递增与 epoch/Stopping 复查回退后测不出（见上方说明）。缺的接缝：openOnce 返回之后、复查之前能停住的钩子 |
| U02 | 38cca17（锁的部分）、bdc099e（其余部分） | 不在 preview.mu 内查插件（锁顺序）；detach 竞态守卫；sync 帧大小上限 | 标注的投递、确认、交接、在途已由 P01–P07 覆盖。锁顺序问题的后果是与插件宿主的锁互相等待，要在 Plugins 持锁时回调预览才能观察，现有接缝做不到；detach 守卫与帧上限本轮未写 |
| U03 | c82c3f0（其余部分） | MCP 配置并发写共用临时文件；边车就绪不唤醒预览 | pins.sync 缺字段已由 P07 覆盖。其余两项本轮未写：前者可以并发调 `pluginMCPConfig`，后者要能发出边车状态变化（`OnSidecarState`） |
| U04 | 6268232 | 超大未跟踪文件整个读进内存 | 只改了内存占用，结果不变；属性观察不到，除非测内存 |
| U05 | 349f56f、f43e555、3ea54f4 | ADE 任务面板、队列、共享 worktree、执行权限 | 任务在重启后重推的顺序已由 H02 覆盖（bbe4100 的边车部分）。其余要 git worktree 加本机/组织执行者运行时。现有单元测试里没有假执行者，只有 e2e（`-tags e2e`，要 dsh 与构建好的二进制）有 |
| U06 | 9ce6671 | 卸载后写回会话视图；边车断开后任务确认未撤回；移动任务文件夹时没校验启动目录 | 要边车进程与 shell/App 一起跑；app、shell 的现有单元测试都不起假边车 |
| U07 | 3561199 | 组织工作区调整设置后重启空闲运行时 | 4e2a2b2、780189c 已由 E01、E02 覆盖。这一条走 owner 的 launch hook，要假边车答 launchHook，本轮未写 |
| U08 | fbf3a80（其余部分） | 写安装记录失败时回滚、替换前复查依赖、旧模型迁移、接管中不可关闭 | 回滚的一般情形已由 I01–I05 覆盖。“写记录失败”要让 installed.json 写不进去（只读目录），假 dsh 已有，本轮未写；其余是 App 启动迁移与 UI 流程 |
| U09 | bebafe0（锁的部分）、4548c28（其余部分） | 重建商店 profile 时重入插件宿主的锁；启动失败重试；重启后补发输入；重建前停边车 | 插件宿主加 dsh 加边车同时在线 |
| U10 | 14bb847、f65d22f | 钩子环境变量 owner 优先、attach 不接管用户的包；打开后再查 owner、拒绝已卸载 owner 的工作区 | 08dc155 已由 O01、O02 覆盖。14bb847 的环境变量部分已有 `api_test.go` 单元测试；其余本轮未写 |
| U11 | 63136b9、afa4f64 | 工作区事件按运行时配对、按序送达；卸载时停在途启动；删除 profile 的顺序 | 要 App 的插件宿主与假边车一起跑，本轮未写 |
| U12 | 75bbff2（快照部分） | 签名、检查、安装绑定同一份快照 | 拒绝手装副本、回滚失败的 profile、卸载先标不完整已由 I01–I04 覆盖。快照部分要在 Prepare 与 Install 之间改源文件，本轮未写 |
| U14 | 8f81179、2dadadc（其余部分）、c405913（UI 部分） | 已装版本单独记录；凭据库读不到时不导出；二次启动的链接转发；设置切换时带回已清空的值 | 分别属于 UI 状态或 cmd/main 流程；本轮未写 |
| U15 | a77aa00 | VerifyClaimOwnership | #73 的其余修复已由 M01–M14、S01–S07、A01 覆盖。这个函数在 main 上已无调用方（被 HMAC 账号证明取代），没有行为可测 |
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
