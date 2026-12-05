# alcove-core 不变量清单

基线提交：`a77aa00`（含 cce1efe 的运行时修复）。范围：internal/runtime、internal/plugins（host、pkg、sidecar、sig）、
internal/hostipc、internal/jsonrpc、internal/update、internal/netproxy、internal/diag、internal/dsh、internal/profile（部分）。
不含 internal/mesh、internal/app、internal/shell。

状态取值：
- **已证明**：Z3，或对完整有限域的穷举/模型检验（写明域与模型↔代码对应）。
- **反例**：在真实代码上复现，有失败的 `*_invariant_cex_test.go`（`-tags invariants_cex`）。
- **已修复（反例测试转正）**：代码已修，原反例测试移到同包不带 tag 的 `*_invariant_fixed_test.go`，`go test ./...` 就跑并通过。
- **仅测试未证伪**：属性测试、差分测试、模糊测试、`-race` 随机交错。
- **未处理**：只有模型反例或只读代码得出的疑点，未在真实代码上确认。

方法缩写：TLC = TLA+ 模型检验；gdb = gdb non-stop 固定调度；PBT = 属性测试；Diff = 与参考实现差分；Fuzz = Go 原生模糊测试。

| ID | 陈述 | 源 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-RT-1 | 同一 Key 的并发 Ensure 共享一次启动，只拉起一个进程、返回同一 *Process | runtime/manager.go:241-330 | -race 并发测试（假运行时进程） | 仅测试未证伪 | `TestInvEnsureConcurrentSharesOneStart` | — |
| INV-RT-2 | 启动中的 Stop 等启动结束并停掉它，Ensure 得到错误（cce1efe 的回归） | runtime/manager.go:283-330、434-470 | -race 测试 | 仅测试未证伪 | `TestInvStopDuringStartWaitsAndStops` | — |
| INV-RT-3 | 崩溃的进程被 watch 驱逐，下一次 Ensure 启动新进程 | runtime/manager.go:369-386 | -race 测试 | 仅测试未证伪 | `TestInvCrashEvictedAndRestarted` | — |
| INV-RT-4 | 随机交错 Ensure/Stop/StopAll/自停/被杀后 StopAll，不留孤儿进程、Keys 为空、不返回已退出进程 | runtime/manager.go | -race 随机交错（默认 6 轮，另跑过 30 轮） | 仅测试未证伪 | `TestInvRandomInterleavingNoOrphans`（`INV_ROUNDS=30`） | — |
| INV-RT-5 | Stop(k)/StopAll 返回时 k 已无进程在跑（注释 "nothing for k is left running on return"） | runtime/manager.go:323-344、434-470、492 | TLC + 真实复现 | 已修复（反例测试转正） | `manager_invariant_fixed_test.go`：`TestCexStopAllReturnsWhileStoppedStartStillRuns` | CEX-RT-1：启动方先删 m.starting、再在锁外最长 5 s 停进程；其间 StopAll 约 3 µs 返回，进程仍活 |
| INV-RT-6 | Ensure 不返回即将被 Alcove 自己停掉的进程（cce1efe 的意图） | runtime/manager.go:255-270；process.go:421-435 | TLC + 真实复现 | 已修复（反例测试转正） | `manager_invariant_fixed_test.go`：`TestCexEnsureReturnsRuntimeAboutToIdleExit` | CEX-RT-2：复用不算活动；空闲计时器在调用方首个请求中途触发，请求得到 connection closed |
| INV-RT-7 | JSON-RPC 连接已死的运行时不会再被 Ensure 返回 | runtime/process.go:216-235；jsonrpc/conn.go:103-110 | 真实复现 | 已修复（反例测试转正） | `manager_invariant_fixed_test.go`：`TestCexOversizeLineLeavesDeadConnectionRuntime`、`TestInvDeadConnectionRuntimeReplaced` | CEX-RT-3：>64 MiB 的一行关掉连接，进程不退出，Ensure 一直返回它 |
| INV-RT-8 | 同一 Key 至多一个“活着且未被要求停止”的进程 | runtime/manager.go | TLC | 未处理 | `RuntimeManager_onealive.cfg` 违反（深度 10） | 仅模型：新启动在旧启动方 markStopping 之前完成；窗口过窄，真实代码未复现 |
| INV-RT-9 | 每个 Ensure 与 Stop 调用最终都返回（无死锁、无永久等待） | runtime/manager.go:241-470 | TLC 活性（公平进程） | **已证明**（有界：2 Ensure、2 Stop、3 进程，单 Key；对应见 .tla 头注释） | `RuntimeManager_live.cfg`：4,161,175 状态全部检完 | — |
| INV-SC-1 | Start 后 Stop：状态 stopped、PID 0、进程已退出 | plugins/sidecar/manager.go:172-240、442 | -race 测试 | 仅测试未证伪 | `TestInvSidecarStartStop` | — |
| INV-SC-2 | MaxCrashes 次崩溃后停在 crashed，不再自动重启 | plugins/sidecar/manager.go（supervise） | -race 测试 | 仅测试未证伪 | `TestInvSidecarCrashLimit` | — |
| INV-SC-3 | methodCaps 里每个方法，未授予对应能力一律 CodeNotGranted | plugins/sidecar/api.go:361 | 穷举 methodCaps | 仅测试未证伪 | `TestInvMethodCapsGate` | — |
| INV-SC-4 | UI 贡献只能注册到已授予对应能力的类型 | plugins/sidecar/api.go:348、826-840 | 穷举 contributionCaps | 仅测试未证伪 | `TestInvContributionCapsGate` | — |
| INV-SC-5 | 设置命名空间：不同合法插件名的名下命名空间不相交；无 policy_write 者（含名为 policy 的包）不能写 policy | plugins/sidecar/api.go:804-823；pkg/pkg.go:462 | Z3（nameRe 逐字翻译成 Z3 正则）+ PBT | **已证明** | `settings_ns_z3.py` P1–P4；`TestInvSettingsNamespaceIsolation`（2 万例） | — |
| INV-SC-6 | Stop 返回后不会停在 starting，可以再次 Start | plugins/sidecar/manager.go:182-203、219-231 | TLC + gdb | 已修复（反例测试转正） | `lifecycle_invariant_fixed_test.go`：`TestCexSidecarStuckStartingSched`（`gdb/run.sh stuck_starting`，修复后 PASS） | CEX-SC-1：Stop 落在 Start 解锁与 setState(Starting) 之间，状态永久 starting，Start 报 already starting |
| INV-SC-7 | Stop 返回后状态不是 running | plugins/sidecar/manager.go:232-236 | TLC + gdb | 已修复（反例测试转正） | `lifecycle_invariant_fixed_test.go`：`TestCexSidecarRunningAfterStopSched`（`gdb/run.sh running_after_stop`，修复后 PASS） | CEX-SC-2：Stop 落在解锁与 setState(Running) 之间，状态 running、PID 0 |
| INV-SC-8 | 边车管理器无数据竞争 | plugins/sidecar/manager.go:187、555 | -race | 已修复（反例测试转正） | `lifecycle_invariant_fixed_test.go`：`TestCexSidecarSpecRace`（-race） | CEX-SC-3：running() 不持 p.mu 读 p.spec.Name，Start 在 p.mu 下写 p.spec |
| INV-SC-9 | 插件可设的环境变量保留集在 MCP 与运行时注册之间一致 | plugins/sidecar/api.go:917-943；pkg/pkg.go:95-98 | 读代码 | 未处理 | — | runtime.register/ensure 允许 PATH、NODE_OPTIONS，alcove.mcp 禁止；注册方本就自选命令，疑似设计如此，未写测试 |
| INV-JR-1 | 并发 Call 的 id 唯一；乱序回应时每个 Call 拿到自己的结果；全部返回后 pending 为空 | jsonrpc/conn.go:199-243 | -race，300 并发乱序 | 仅测试未证伪 | `TestInvCallIDsUniqueAndPaired` | — |
| INV-JR-2 | 连接结束时所有挂起 Call 被唤醒得 ErrClosed，之后的 Call 立即 ErrClosed | jsonrpc/conn.go:103-140 | -race | 仅测试未证伪 | `TestInvCloseWakesPendingCalls` | — |
| INV-JR-3 | 并发写不交错：每行一条完整 JSON，条数守恒 | jsonrpc/conn.go:86-100、176 | -race，16×20 条 100 KB | 仅测试未证伪 | `TestInvConcurrentWritesDoNotInterleave` | — |
| INV-JR-4 | 对端请求的响应原样回送 id（数字、字符串、大整数、负数、小数），每请求恰一响应 | jsonrpc/conn.go | 测试 | 仅测试未证伪 | `TestInvResponseEchoesRequestID` | — |
| INV-JR-5 | 分帧往返：任意参数编码成恰好一行并能解回原值 | jsonrpc/conn.go:176 | Fuzz 60 s（40,763 次） | 仅测试未证伪 | `FuzzInvFrameRoundTrip` | — |
| INV-JR-6 | 超时的 Call 删掉自己的 pending；迟到响应不错配给后来的 Call | jsonrpc/conn.go:237-242 | -race | 仅测试未证伪 | `TestInvTimedOutCallCleansUp` | — |
| INV-JR-7 | Call 返回后 pending 中不再有它的 id | jsonrpc/conn.go:207-216 | 测试 | 已修复（反例测试转正） | `conn_invariant_fixed_test.go`：`TestCexCallLeaksPendingOnMarshalError` | CEX-JR-1：params 编码失败直接 return，pending[id] 泄漏 |
| INV-JR-8 | 单条坏行不影响其后的合法帧（包注释 "Malformed lines are ignored"） | jsonrpc/conn.go:4、103-110 | 测试 | 已修复（反例测试转正） | `conn_invariant_fixed_test.go`：`TestCexOversizeLineKillsConnection`、`TestInvReadLineEdges` | CEX-JR-2：>64 MiB 的一行让 Serve 以 ErrTooLong 结束，整条连接关闭 |
| INV-HI-1 | 一次性令牌只能握手一次；错令牌回 -32012 并断开 | hostipc/hostipc.go:230-250 | 测试 | 仅测试未证伪 | `TestInvOneTimeToken` | — |
| INV-HI-2 | 握手前的请求一律 -32012，通知不送到 Handler | hostipc/hostipc.go:204-227 | 测试 | 仅测试未证伪 | `TestInvNothingBeforeHello` | — |
| INV-HI-3 | 协议被接受 ⇔ hello.protocol == Protocol + "/" + m（m ∈ Majors）；不接受时列出支持版本 | hostipc/hostipc.go:254-269 | Z3（strings.Cut 关系式编码）+ 测试 | **已证明**（前提：Protocol 不含 "/"、m 非空；真实配置满足） | `hostipc_protocol_z3.py`；`TestInvProtocolWhitelistExact` | （前提必要性：m 为空时 "P" 也被接受，真实配置无此情形） |
| INV-HI-4 | 顺序使用时 OnAttach/OnDetach 成对；可复用令牌 Revoke 后连接关闭、Shared 为空、再握手被拒 | hostipc/hostipc.go:112-140、177-202 | 测试 | 仅测试未证伪 | `TestInvAttachDetachPairedAndRevoke` | — |
| INV-HI-5 | 已握手的连接再发 host.hello（顺序）回 -32010 | hostipc/hostipc.go:209-213 | 测试 | 仅测试未证伪 | `TestInvSecondHelloSequentialRefused` | — |
| INV-HI-6 | 每条连接至多一个 Attachment；连接关闭后不再被 Attachment()/Shared() 返回 | hostipc/hostipc.go:204-213、270-290 | 固定调度（测试持 s.mu） | 已修复（反例测试转正） | `hostipc_invariant_fixed_test.go`：`TestCexConcurrentHelloLeaksAttachment` | CEX-HI-1：两条不等回应的 host.hello 都握手成功，第一个 Attachment 永不 OnDetach |
| INV-PKG-1 | Inspect 拒绝符号链接、硬链接、设备、FIFO 与任何逃出 package/ 的路径；拒绝重复 package.json | plugins/pkg/pkg.go:158-212、466-482 | 测试 | 仅测试未证伪 | `TestInvInspectRejectsUnsafeEntries` | — |
| INV-PKG-2 | ArchivePath 接受的只有普通文件/目录；结果 Join 到任意根下不逃出根，不含 `\` 与 `:` | plugins/pkg/pkg.go:466-482 | Fuzz | 仅测试未证伪 | `FuzzInvArchivePath` | — |
| INV-PKG-3 | 声明任一安装脚本的包不可安装；未知能力一律报 capability（能力只能取 KnownCapabilities） | plugins/pkg/pkg.go:133、155、255-279 | PBT | 仅测试未证伪 | `TestInvCheckScriptsAndCapabilities` | — |
| INV-PKG-4 | Satisfies（engines.dsh、alcove.host）与 npm 的 node-semver 一致 | plugins/pkg/pkg.go:353-396 | Diff（2 万对） | 已修复（反例测试转正） | `pkg_invariant_fixed_test.go`：`TestCexSatisfiesDiffersFromNpm`；`TestInvSatisfiesMatchesNodeSemver`（不再豁免任何差异类，含带运算符的 `*`） | CEX-PKG-2：`~0.0.0` 不设上界；预发布遇 `>1.1`；带运算符的 `*` |
| INV-PKG-5 | Check 判定所依据的 package.json 字段与 pnpm/dsh 安装时读到的一致 | plugins/pkg/pkg.go:40-44、204、255-257、411-421 | 测试 + node 交叉验证 + pnpm 10.28 实测 | 已修复（反例测试转正） | `pkg_invariant_fixed_test.go`：`TestCexCaseFoldedKeyHidesScriptsAndDependencies`、`TestCexCaseFoldedKeyAloneIsIgnored` | CEX-PKG-1：`"Scripts":null` / `"ſcripts":null` / `"DEPENDENCIES":null` 让 Go 看到空 map |
| INV-PKG-6 | ArchivePath 的结果是包内局部路径；Inspect 读的 package.json 就是包管理器读的那份 | plugins/pkg/pkg.go:466-482 | 测试 + pnpm 10.28 实测 | 已修复（反例测试转正） | `pkg_invariant_fixed_test.go`：`TestCexArchivePathDoubleSlash` | CEX-PKG-3：`package//package.json` → `/package.json`；pnpm 先到先得用它，Inspect 检查的是另一份 |
| INV-SIG-1 | 签名不可绕过：改包任一字节、翻转签名任一位、截断/空/非 base64、他包签名、不受信任密钥，一律失败 | plugins/sig/sig.go:61-75 | PBT（500 个随机包 × 各种篡改） | 仅测试未证伪 | `TestInvSignatureCannotBeBypassed` | — |
| INV-HOST-1 | Prepare 的签名关卡（AllowUnsigned=false）：缺/空/他包/他钥/签后改包都在 signature 步失败；签名绑定私有快照的摘要 | plugins/host/install.go:143-176 | 测试 | 仅测试未证伪 | `TestInvPrepareSignatureGate` | — |
| INV-UPD-1 | mygo 的版本比较 Compare 是全预序（反对称一致、传递） | mygo@v0.7.4 internal/update/update.go:115-170 | 穷举（go:linkname 调真实实现） | **已证明**（域：字母表 {0,1,9,a,.,-,+,v}、长度 ≤5，37,449 串、14 亿对） | `TestInvCompareIsTotalPreorder`（`INV_COMPARE_LEN=5`） | — |
| INV-UPD-2 | Compare 的语义化版本要点：数字按数值、预发布先于正式、构建元数据不参与 | 同上 | 测试 | 仅测试未证伪 | `TestInvCompareSemverBasics` | — |
| INV-UPD-3 | 更新源只接受 https（http 仅限本机）；Mirror.Open 只请求 Base 下的单个文件名 | update/update.go:107-143 | PBT | 仅测试未证伪（".." 例外见 INV-UPD-6，已修复） | `TestInvMirrorStaysUnderBase` | — |
| INV-UPD-4 | 更新源不能让应用装上比当前更旧的版本（包注释："a mirror can serve updates but not change them"） | update/update.go:1-8、97-143；mygo updater.go:187-205、349-391 | 真实代码（Mirror → checkUpdate → download） | **反例** | `TestCexMirrorCanDowngrade` | CEX-UPD-1：清单 version 未签名，旧版签名归档标成 99.0.0 即被提供并验签通过 |
| INV-UPD-5 | Compare 对任意长度的数字段按数值排序 | mygo internal/update/update.go:142-160 | 测试 | **反例** | `TestCexCompareHugeNumbers` | CEX-UPD-2：超 int 的数字段按字典序，1e20 < 99999999999999999999 |
| INV-UPD-6 | Mirror.Open 不会请求 Base 之外 | update/update.go:130-140 | 测试 | 已修复（反例测试转正） | `update_invariant_fixed_test.go`：`TestCexMirrorOpenDotDot` | CEX-UPD-3：URL 以 ".." 结尾时请求 Base/.. |
| INV-NP-1 | validateURL 接受的带 userinfo 的代理地址，在原样、u.String()、JSON、%q、env 行里经 Redact 后不再含 userinfo | netproxy/proxy.go:166-173 | PBT（2 万个合法 URL） | 仅测试未证伪 | `TestInvRedactRemovesUserinfo` | — |
| INV-NP-2 | Strip 去掉代理变量一切大小写写法，其余条目原样保序 | netproxy/proxy.go:136-152 | PBT | 仅测试未证伪 | `TestInvStripCaseInsensitive` | — |
| INV-NP-3 | Resolve 的结果要么为空、要么每个地址都通过 validateURL；off 恒为空 | netproxy/proxy.go:63-133 | PBT + 种子组合 | 仅测试未证伪 | `TestInvResolveOnlyValidProxies` | — |
| INV-DIAG-1 | 登记的秘密（两端无空白）以原样或 JSON 转义形式出现时，redact 后都不再出现 | diag/diag.go:170-198 | PBT（2 万例） | 仅测试未证伪 | `TestInvRegisteredSecretsNeverSurvive` | — |
| INV-DIAG-2 | 凭据库中的每个秘密都不出现在诊断包里 | diag/diag.go:170-180；core/credentials/credentials.go:181-200 | 测试 | 已修复（反例测试转正） | `diag_invariant_fixed_test.go`：`TestCexSecretWithTrailingNewlineLeaks` | CEX-DIAG-1：秘密带尾随换行时登记原值，日志里不带换行的密钥原样导出 |
| INV-DSH-1 | setEnv 后与 key 不分大小写同名的变量恰一个、在末尾，其余原样保序，不改调用方切片 | dsh/cli.go:250-259 | PBT（2 万例） | 仅测试未证伪 | `TestInvSetEnvSingleCaseInsensitive` | — |

统计：共 52 条；已证明 4；反例 2（INV-UPD-4、INV-UPD-5，均在依赖 mygo 内部，见下）；已修复（反例测试转正）14；仅测试未证伪 30；未处理 2。

未修的两条：
- INV-UPD-4（CEX-UPD-1，降级）：mygo 的签名只覆盖归档的 SHA-256，清单里的 version 不在签名内，Alcove 拿不到
  归档与版本之间的任何绑定（下载、验签、安装都在 mygo 的 `Update.Install` 内部完成）。要修须改 mygo 的发布与
  签名格式（例如签 `版本 || SHA-256`，或在归档里放签名的版本并在安装前核对），属上游的协议级改动。
- INV-UPD-5（CEX-UPD-2，超长数字段）：比较在 mygo 的 `internal/update.Compare` 里，Alcove 无法替换；须上游修。
