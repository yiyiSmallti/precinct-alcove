# 不变量清单：alcove-mesh-app

范围：`internal/mesh`（auth、crypto、relay、manager.go、protocol.go、store.go）、`internal/app`、`internal/shell`（设备切换/远程镜像部分）。
基线提交：`a77aa00`（feat(mesh): 多设备端到端加密、全量镜像远程控制与页面内设备切换）。

状态取值：**已证明**（Z3 / 有界穷举模型检验覆盖整个有限域，或忠实形式化，见 `proofs/alcove-mesh-app/README.md` 的对应与抽象说明）、
**找到反例**（真实代码上有最小复现测试）、**已修复（反例测试转正）**（fix-B 修复后，反例测试移入不带构建标签的 `*_invariant_fixed_test.go`，作为普通测试运行并通过）、**仅测试未证伪**（随机/模糊/并发测试未发现问题，不算证明）、
**不变量不成立（设计如此）**、**未处理**。

运行方式：

```sh
go test ./internal/mesh/... ./internal/app/ ./internal/shell/ -run 'Inv' -race     # 不变量测试（常规 go test 也会跑）
go test ./internal/mesh/... ./internal/app/ ./internal/shell/ -run 'Cex|Fix' -race    # 已修复的反例与补充回归测试（普通测试）
go test -tags invariants_cex ./internal/shell/ -run Cex -v                               # 仍保留的反例（预期失败），见 INV-S6
GOARCH=386 go test ./internal/mesh/crypto/ -run TestCex_FrameLength32 -v                   # 32 位（已修复）
go test ./internal/mesh/crypto/ -run '^$' -fuzz FuzzReadRawFrame -fuzztime 60s   # 其余 Fuzz*：FuzzHandshakeServer/Client、FuzzDecodeInvite、FuzzReadLine
```

## 一、加密层 internal/mesh/crypto

| 编号 | 陈述 | 出处（文件:行） | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-C1 | 分帧往返：`readRawFrame(writeRawFrame(p)) = p`（len≤maxLen），超长帧被拒 | crypto/e2ee.go:552-575 | 表驱动测试 + fuzz | 仅测试未证伪 | `TestInv_RawFrameRoundtrip`；`FuzzReadRawFrame` 60s ≈600 万次 | — |
| INV-C2 | SecureConn 字节流往返（任意分段写、任意大小读，跨 32KiB 分块） | e2ee.go:487-545 | 随机测试 | 仅测试未证伪 | `TestInv_SecureConnStreamRoundtrip` | — |
| INV-C3 | 数据帧篡改、重放、重排、丢帧、截断一律在读端报错，不交付错误明文 | e2ee.go:487-514 | 测试（5 类变异） | 仅测试未证伪 | `TestInv_TamperReplayReorderRejected` | — |
| INV-C4 | 握手相互认证：双方拿到的是对方真实公钥/设备 id；ClientAuth 任一比特被改即失败；Authorizer 拒绝会传播到对端 | e2ee.go:121-350 | 测试 + 篡改注入 | 仅测试未证伪 | `TestInv_HandshakeAuthenticatesBothKeys`、`TestInv_HandshakeClientAuthTamperRejected`、`TestInv_HandshakeRejectPropagates` | — |
| INV-C5 | 握手解析对任意畸形输入不 panic、不放行 | e2ee.go:121-350 | Go fuzz | 仅测试未证伪 | `FuzzHandshakeServer` 60s ≈380 万次、`FuzzHandshakeClient` ≈100 万次 | — |
| INV-C6 | Close 后 Write 返回错误；Close 不被阻塞中的写卡住 | e2ee.go:516-550 | 测试 | 仅测试未证伪 | `TestInv_WriteAfterCloseFails`、`TestInv_CloseUnblocksStalledWriter` | — |
| INV-C7 | 被接受的帧满足 0≤n≤maxLen（分配量有界） | e2ee.go:562-575（`int(n) > maxLen`） | Z3 位向量 | 已修复（反例测试转正） | `internal/mesh/crypto/e2ee32_invariant_fixed_test.go`：`TestCex_FrameLength32`（32 位平台编译运行）；长度比较改为 64 位 | CEX-C3：32 位平台 n=0x80000000 绕过检查，`make` panic |
| INV-C8 | 同一方向 nonce = salt‖BE64(seq) 对 seq 单射 | e2ee.go:500-503、531-534 | Z3 位向量 | **已证明** | `proofs/.../nonce.py`；`TestInv_WriteSeqAdvancesPerFrame`（第 i 帧恰用 seq=i） | — |
| INV-C9 | 同一 SecureConn 不会用同一 (key, nonce) 加密两段不同明文 | e2ee.go:516-545 | 故障注入测试 | 已修复（反例测试转正） | `internal/mesh/crypto/e2ee_invariant_fixed_test.go`：`TestCex_NonceReuseAfterFailedWrite` | CEX-C1：底层写失败后 wSeq 不前进、连接不作废，下一次 Write 复用 nonce |
| INV-C10 | AccountVerified ⟺ 双方 AccountSecret 相同；MAC 绑定 client/server 角色 | e2ee.go:354-385 | 测试 | 仅测试未证伪 | `TestInv_AccountProofIffSameSecret`、`TestInv_AccountMACRoleBound` | — |
| INV-C11 | 未被认证/授权的对端拿不到可离线验证账号口令的材料 | e2ee.go:295-305（ServerAuth 先于验证客户端发送）、auth.go:210 | 反例测试 | 已修复（反例测试转正） | `internal/mesh/crypto/e2ee_invariant_fixed_test.go`：`TestCex_UnauthenticatedClientGetsOfflinePassphraseOracle`（现走“未泄露”分支）、`TestFix_ServerAccountMACOnlyAfterClientProof`、`TestFix_ServerAuthClaimOnlyInAck`（服务端 `AuthClaim` 也只在最终 ack 里给已授权的客户端）、`TestFix_ClientAcceptsLegacyServerAccountMAC`；残余风险见下方“修复说明” | CEX-C2：任意客户端一次连接拿到 AccountMAC，离线字典恢复口令 |

## 二、设备管理 internal/mesh（manager.go / store.go / protocol.go）

| 编号 | 陈述 | 出处 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-M1 | 配对码 Encode/Decode 往返；过期拒绝；畸形输入不 panic | store.go:70-110 | 测试 + fuzz | 仅测试未证伪 | `TestInv_InviteRoundtrip`、`TestInv_InviteExpiredRejected`、`FuzzDecodeInvite` 45s ≈108 万次 | — |
| INV-M2 | 只读白名单恰为 {snapshot, transcript.get}；只读对端调用任何写方法被拒 | protocol.go:51-58、manager.go:1061-1072 | 枚举全部方法常量 + 端到端测试 | 仅测试未证伪 | `TestInv_ReadOnlyWhitelistExact`、`TestInv_ReadOnlyPeerCannotWrite` | — |
| INV-M3 | PeerStore（含吊销表、重新加载）与 map 模型行为一致 | store.go:100-265 | 基于模型的随机操作序列（60 种子×80 步） | 仅测试未证伪 | `TestInv_PeerStoreModel` | —（PairedAt 例外见 INV-M12） |
| INV-M4 | 配对码一次性：并发 8 次使用恰好 1 次成功；过期/错 token 拒绝 | manager.go:372-396、986-995 | 并发测试 | 仅测试未证伪 | `TestInv_PairTokenOneTimeUnderConcurrency`、`TestInv_PairTokenExpiryAndMismatch` | — |
| INV-M5 | 已信任 deviceId 必须用记录里的公钥，同 id 不同钥被拒 | manager.go:969-983 | 测试 | 仅测试未证伪 | `TestInv_TrustedIDRequiresSameKey` | — |
| INV-M6 | （顺序执行时）吊销后不能再连接、同账号路径也不能自动信任回来 | manager.go:651-675、1021-1044 | 测试 | 仅测试未证伪 | `TestInv_RevokeSequentialBlocksReconnect` | 并发情形见 INV-T1 |
| INV-M7 | 关闭远程控制后已有入站会话被断开、新连接被拒 | manager.go:297-310、904 | 测试 | 仅测试未证伪 | `TestInv_DisableControlDropsSessions` | — |
| INV-M8 | makeTrustedPeer 生成的记录能通过消费方 PubKey() 校验 | store.go:47、268 | 随机 200 组密钥 | 仅测试未证伪 | `TestInv_MakeTrustedPeerPubKeyRoundtrip` | — |
| INV-T1 | 吊销最终性：RevokePeer 返回后，该设备不在信任库、无入站会话、无出站连接（任意并发交错下） | manager.go:597-675、901-1060 | TLA+（`MeshTrust.tla`）+ 真实代码反例 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_RevokeDuringConnectResurrectsPeer`、`TestCex_RevokeDuringInboundHandshakeKeepsControl`、`TestCex_RevokeVsAuthorizeInboundStress`、`TestCex_SessionSurvivesClose`、`TestFix_ConnectAfterRevokeNotRegistered`；TLC `MeshTrust_Fixed.cfg`（977 态无违反） | CEX-M1/M2/M10：握手中途吊销，记录被 Upsert 复活或会话照常登记，被吊销设备保有完全控制 |
| INV-T2 | 降级最终性：SetPeerRole(readonly) 返回后，信任库与所有活动会话都是只读 | manager.go:597-633、677-690、901-948 | TLA+ + 真实代码反例 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_RoleDowngradeLostForInflightSession`、`TestCex_ConnectUpsertRevertsRole`；TLC `MeshTrust_Fixed.cfg` | CEX-M3/M4：在途会话仍为 full；Connect 的 Upsert 把磁盘角色改回 full |
| INV-M9 | 会话 Role 的读写互斥（无数据竞争） | manager.go:683（写，持 m.mu）vs 1071（读，不持锁） | -race | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_PeerRoleDataRace`（`-race`） | CEX-M5：race detector 报告 |
| INV-M10 | Manager.Close 之后不存在可用会话 | manager.go:230-260、922-948 | 闸门注入测试 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_SessionSurvivesClose` | CEX-M6：握手中的会话在 Close 后登记，仍能执行写方法 |
| INV-M11 | 同账号自动信任需要对账号所有权的、不可离线猜测的证明 | manager.go:1021-1044、auth.go:149、237 | 端到端反例 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_ForgedClaimPlusGuessedPassphraseGetsFullControl`（现走“被拒”分支）、`TestFix_SameAccountPairingVerifiedWithIdP`、`TestFix_ProofTokenOnlyOnExplicitAccountPairing`、`TestFix_ImpersonatingDeviceGetsNoProofToken`；`internal/mesh/crypto/e2ee_invariant_fixed_test.go`：`TestFix_ProofClaimOnlyAfterServerAccountProof`、`TestFix_ProofClaimDeliveredToProvenServer` | CEX-M7：自签名声明 + CEX-C2 得到的口令 ⇒ 全新设备被写入信任库并获 full 控制 |
| INV-M12 | Upsert 更新已有记录时保留原 PairedAt | store.go:201-230（207 行先填 now，217 行保留分支为死代码） | 测试 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_UpsertDoesNotPreservePairedAt` | CEX-M8：配对时间被改成现在 |
| INV-M13 | 吊销表读/解析失败时 fail-closed（不把被吊销设备当作未吊销），MarkRevoked 不丢旧记录 | store.go:117-157 | 测试 | 已修复（反例测试转正） | `internal/mesh/mesh_invariant_fixed_test.go`：`TestCex_CorruptRevokedFileFailsOpen` | CEX-M9：IsRevoked 吞错返回 false；MarkRevoked 覆盖旧吊销 |
| INV-M14 | 配对单向：仅加入方信任发起方，发起方需另行确认 | manager.go:511-548、986-1000 | 审查 | 不变量不成立（设计如此） | 注释 manager.go:511-512 “saves both sides as trusted peers” | 配对码一用，双方互相以 full 角色信任——文档化行为 |
| INV-N1 | 敲门：来自公网地址、ClientHello 里 `k` 缺失或错误的直连，主机写出的字节数为 0；私网/回环/ULA/Tailscale/中继来源可以不带 `k`（带了照样校验）；公网来源有握手并发上限与按来源（IPv4 地址、IPv6 /64）的限速和拉黑 | crypto/e2ee.go（HandshakeServer 的 `RequireKnock`）、knock.go、manager.go handleInbound | 测试 + fuzz | 仅测试未证伪 | `TestInv_KnockRejectedWritesNothing`、`TestKnockAccepted`、`TestKnockOptionalWhenNotRequired`、`TestInv_KnockInbound`、`TestPublicSource`、`TestKnockGateLimits`；`FuzzHandshakeServer` 加了带 `k` 的种子并检查被敲门拒绝时写出 0 字节 | — |
| INV-N3 | 地址发布：`DirectAddrs` 不含链路本地、回环、带 zone 的 IPv6，在能读到标志的平台（macOS）上不含临时、已弃用的 IPv6；每网卡至多 2 个、总数至多 4 个 IPv6 | addrs.go、addrflags_darwin.go、manager.go DirectAddrs | 表驱动测试 + 本机实测 | 仅测试未证伪 | `TestPickIPv6`、`TestInv_DirectAddrsIPv6` | — |

## 三、中继 internal/mesh/relay

| 编号 | 陈述 | 出处 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-R1 | 转发不串线：每条 dial 只与目标设备的 accept 拼接；accept 必须带对应 deviceId；同 id 已有不同公钥时注册被拒 | relay/relay.go:159-215、272-360 | 4 设备 48 路并发回显测试 + 单元测试，-race | 仅测试未证伪 | `TestInv_RelayRoutesToTargetOnly`、`TestInv_AcceptRequiresTargetDeviceID`、`TestInv_RegisterDifferentKeyRejected` | — |
| INV-R2 | 控制行读取：≤maxLen 的行完整返回、超长报错、不越界 | relay.go:644-670 | 边界测试 + fuzz | 仅测试未证伪 | `TestInv_ReadLineBoundary`、`FuzzReadLine` 45s ≈254 万次 | — |
| INV-R3 | 某 deviceId 的在线身份只属于持有对应私钥的设备 | relay.go:186-215（只比对自报公钥，206 行；空公钥不比对） | 反例测试 | 已修复（反例测试转正） | `internal/mesh/relay/relay_invariant_fixed_test.go`：`TestCex_RelayPresenceHijackWithPublicKey`、`TestCex_RelayEmptyKeyTakeover`、`TestFix_RelayProvenRegistrationReclaimsPresence` | CEX-R1：用公开的公钥即可顶替注册、踢掉受害者并截获拨号；CEX-R1b：受害者无公钥时任意公钥可顶替 |
| INV-R4 | list_account 只能列出与自己注册时 accountKey 相同的设备 | relay.go:245-246、254-270 | 反例测试 | 已修复（反例测试转正） | `internal/mesh/relay/relay_invariant_fixed_test.go`：`TestCex_RelayListAnyAccount`、`TestFix_RelayListOwnAccount` | CEX-R2：用请求里自带的 accountKey，未绑定账号的连接可枚举任意账号的设备名、公钥、局域网地址 |

## 四、账号 internal/mesh/auth

| 编号 | 陈述 | 出处 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-A1 | SignClaim 的产物总能通过 VerifyClaim（含 issuer 尾部 `/`、空白规范化） | auth/auth.go:130-176 | quick 随机 + 边界 | 仅测试未证伪 | `TestInv_SignVerifyClaimRoundtrip` | — |
| INV-A2 | 单个签名字段被改、换设备、换钥均验证失败 | auth.go:149-176 | 变异测试 | 仅测试未证伪 | `TestInv_ClaimTamperRejected` | 跨字段搬运见 INV-A7 |
| INV-A3 | AccountKeyFor 对 provider 大小写/空白、issuer 尾部 `/` 规范化一致 | auth.go:117-126 | 测试 | 仅测试未证伪 | `TestInv_AccountKeyNormalization` | — |
| INV-A4 | DeriveAccountSecret：空/空白口令 ⇒ nil（禁止无口令自动信任），否则确定的 32 字节 | auth.go:210-220 | quick | 仅测试未证伪 | `TestInv_DeriveAccountSecret` | — |
| INV-A5 | SaveBinding 永不把 ProofToken 写盘、不改调用方对象；解绑后读回 nil | auth.go:600-630 | 测试 | 仅测试未证伪 | `TestInv_BindingNeverPersistsProofToken` | — |
| INV-A6 | AccountKeyFor 单射：不同 (provider, issuer, subject) ⇒ 不同 AccountKey | auth.go:117-126 | Z3 字符串 + 测试 | 已修复（反例测试转正） | `internal/mesh/auth/auth_invariant_fixed_test.go`：`TestCex_AccountKeyNotInjective`（字段不含 `\|` 时编码与旧版逐字节相同） | `proofs/.../account_key.py`、`TestCex_AccountKeyNotInjective` | CEX-A1：`("https://idp\|x","u")` 与 `("https://idp","x\|u")` 撞键 |
| INV-A7 | claimPayload 编码单射（签名不能在不同声明间搬运） | auth.go:173-176 | 测试 | 已修复（反例测试转正） | `internal/mesh/auth/auth_invariant_fixed_test.go`：`TestCex_ClaimSignatureTransplant` | CEX-A2：同一签名验证通过另一组 issuer/subject |
| INV-A8 | 企业微信 Subject 的 corp 前缀来自 IdP 应答 | wecom_feishu.go:159-215（211 行 `firstNonEmpty(corpID, out.CorpID)`） | httptest 反例 | 已修复（反例测试转正） | `internal/mesh/auth/auth_invariant_fixed_test.go`：`TestCex_WeComCorpFromCaller`。IdP 给出 corpid 时以 IdP 为准；真实企业微信的 auth/getuserinfo 不返回 corpid，此时仍回退到声明里的 corp（令牌本身按企业签发），不另外拒绝，否则同账号信任在企业微信上无法使用（`e2e/mesh_test.go` 的 TestMeshWeComAndFeishuAuth） | CEX-A3：调用方传入的 corpID 覆盖 IdP 的 corpid |
| INV-A9 | OAuth 回环回调只接受 state 正确的请求，其他请求不影响登录 | wecom_feishu.go:355-411（auth.go:323 起 LoginPKCE 同样模式） | 测试 | 已修复（反例测试转正） | `internal/mesh/auth/auth_invariant_fixed_test.go`：`TestCex_LoopbackCallbackAbortedByForeignRequest` | CEX-A4：本机任意进程/网页一个错 state 请求即终止登录 |

## 五、应用层 internal/app

| 编号 | 陈述 | 出处 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-P1 | truncateTitle：≤41 rune、无换行、合法 UTF-8 进合法 UTF-8 出、短串幂等 | app/remote.go:653 | quick 5000 | 仅测试未证伪 | `TestInv_TruncateTitle` | — |
| INV-P2 | 历史游标 historyKey 往返；after 为严格全序；旧版纯时间游标兼容 | app/personal.go:156-186 | 随机 3000 | 仅测试未证伪 | `TestInv_HistoryKeyRoundtripAndOrder` | — |
| INV-P3 | TaskSessionID 生成值总能通过消费方 pluginSessionID 校验；不同插件同 id 不同会话 | app/workspacetasks.go:56、sessions.go:29 | 随机 5000 + 边界 | 仅测试未证伪 | `TestInv_TaskSessionIDPassesConsumer` | 插件标签仅 4 字节，碰撞概率 2^-32（未计为反例） |
| INV-P4 | 远程审批每个请求恰好一个答复生效，其余调用者收到错误 | app/remote.go:180-193 | 并发测试（5000 轮） | 已修复（反例测试转正） | `internal/app/app_invariant_fixed_test.go`：`TestCex_RemoteBrokerDoubleAnswerAccepted` | CEX-P1：第二个答复写入已被取空的缓冲通道，返回 nil 但被丢弃 |
| INV-P5 | runtimeOwner：被插件持有的运行时在持有者未应答时不启动、不回落到个人凭据；持有关系跨重启保持 | app/claims.go:56-111 | 基于模型的随机序列（40 种子×60 步，含重启） | 仅测试未证伪 | `TestInv_RuntimeOwnerNeverFallsBack` | 读失败情形见 INV-P6 |
| INV-P6 | claims 文件读/解析失败时 fail-closed | app/claims.go:30-43（先置 `c.m` 再返回错误） | 测试 | 已修复（反例测试转正） | `internal/app/app_invariant_fixed_test.go`：`TestCex_ClaimsFailOpenAfterLoadError` | CEX-P2：第二次调用跳过加载，回落到个人凭据（返回 owner ""） |
| INV-P7 | 发给对端的 Snapshot 不含机密（注释承诺） | app/remote.go:226-284；netproxy validateURL 允许 userinfo | 测试 | 已修复（反例测试转正） | `internal/app/app_invariant_fixed_test.go`：`TestCex_SnapshotLeaksProxyPasswordToReadOnlyPeer`、`TestFix_RemoteSettingsSaveKeepsRedactedProxyPassword` | CEX-P3：代理 URL 中的用户名/口令发给只读对端 |

## 六、界面状态 internal/shell（设备切换与远程镜像）

| 编号 | 陈述 | 出处 | 方法 | 状态 | 证据 | 反例摘要 |
|---|---|---|---|---|---|---|
| INV-S1 | 本地→远端 A→远端 B→本地，本地视图（同一 map 对象）、当前工作区原样恢复；withLocalState 期间不泄漏远端视图 | shell/devices.go:106-120、240-300 | 真实代码测试 | 仅测试未证伪 | `TestInv_DeviceSwitchRestoresLocal` | — |
| INV-S2 | 远端通知只作用于当前镜像的设备 | devices.go:473 首行 `activeID != n.DeviceID` 守卫 | 代码审查 | 未处理（仅审查，无测试） | — | — |
| INV-S3 | 过期切换不生效：activeClient（若非空）总属于 activeID 对应的设备 | devices.go:178-236、593-620 | TLA+ 有界穷举（`DeviceSwitch_Match.cfg`） | **已证明**（有界：3 设备、gen≤4、连接≤3、刷新≤2） | TLC：26,297,663 个不同状态，无违反 | — |
| INV-S4 | 静止时（无在途 goroutine 与待执行闭包）activeClient 若非空则是活连接；否则界面应显示可重连 | devices.go:178-236、593-601、864 | TLA+ + 真实代码 | 已修复（反例测试转正） | `internal/shell/devices_invariant_fixed_test.go`：`TestCex_SwitchAppliesDeadClient`；TLC `DeviceSwitchFixed.tla` | CEX-S2：断开通知先于切换结果执行，界面挂着已关闭的连接；“刷新”与重新选择该设备都不会重连 |
| INV-S5 | 等待远端审批/提问答案的 goroutine 数 = 挂起项数（不随刷新增长） | devices.go:298-379、381-470 | 真实代码测试 | 已修复（反例测试转正） | `internal/shell/devices_invariant_fixed_test.go`：`TestCex_RemoteApprovalGoroutineLeakOnRefresh` | CEX-S1：200 次快照刷新泄漏 400 个 goroutine |
| INV-S6 | 任务索引持久化的标题 = 界面上的标题 | shell/tasks.go:73（`go Tasks.Put`）、121（`go Tasks.Rename`） | 压力复现 + 确定性调度 | 已修复（反例测试转正） | `internal/shell/devices_invariant_fixed_test.go`：`TestCex_TaskTitleLostByUnorderedIndexWrites`；`TestConversationFromRuntimeEvents` 连跑 50 次（含 `-race`、`GOMAXPROCS=1`）不再偶发。确定性形式 `TestCex_TaskTitleLostDeterministicSchedule` 保留在 cex 文件（它直接测 `tasks.Store` 对乱序的容忍，见文件头说明） | CEX-S3：Rename 先于 Put 执行时标题丢失；也是现有 `TestConversationFromRuntimeEvents` 在高负载下偶发超时的原因 |

## 统计

共 55 条：已证明 2（INV-C8、INV-S3；另有 INV-C7 的 64 位部分、INV-A6 的“无 `|`”条件、INV-T1/T2 的修复模型已证明，但这些条目本身按反例计）；
找到反例 22（fix-B 已全部修复、反例测试转正；INV-S6 的确定性形式仍留在 cex 文件，见该行）；仅测试未证伪 29；不变量不成立（设计如此）1；未处理 1。

## 修复说明（fix-B）

- INV-C11 / INV-M11：服务端不再在 ServerAuth 里发 AccountMAC，只在最终 ack 里、且只发给已用同一口令证明过自己的客户端；
  同账号自动信任（authorizeInbound 路径 3）改为调用 `auth.VerifyClaimOwnership`，向身份提供方独立核验发起方出示的令牌。
  令牌存于系统密钥库（`alcove/mesh-account-proof`），只在 `PairAccountPeer` 发起方出示，ServerAuth 与普通连接一律不带。
- 令牌出示顺序（Codex 在 alcove#78 指出）：发起方先在 ClientAuth 里只带不含令牌的声明并置 `claimFollows`；
  服务端核验客户端口令后回一个中间 ack（`claimWanted` + 自己的 `accountMac`），客户端核验这份 MAC、再跑一次授权回调，
  之后才用第 2 帧补发带令牌的声明，服务端据此授权并用第 3 帧回最终 ack。冒充设备（中继上用公开的账号摘要登记自己的公钥）
  没有口令就给不出 MAC，拿不到令牌。旧版服务端在 ServerAuth 里已经证明了口令，令牌照旧随 ClientAuth 发出。
  残余风险（需要协议重设计，未做）：口令派生仍是无慢哈希的 SHA-256，HMAC 仍可离线验证——用户主动对一个伪造的“同账号设备”
  发起 `PairAccountPeer` 时，对方仍能拿到发起方的 MAC（可离线猜口令），但拿不到令牌。根治需要 PAKE（如 CPace/SPAKE2）。
- 兼容性：旧客户端 ↔ 新服务端时，旧客户端在 ServerAuth 里收不到 MAC，它发起的 `PairAccountPeer` 会失败（配对码与已信任设备连接不受影响）；
  新客户端 ↔ 旧服务端照旧工作。旧版设备发来的同账号自动信任请求不带令牌，新服务端拒绝——需两端都升级并重新绑定账号（以便保存令牌）。
  ack 新增可选字段 `accountMac`、`claimWanted`，ClientAuth 新增可选字段 `claimFollows`（只在新服务端核验过口令时才多走一轮）；中继注册新增可选字段 `proofTime`/`proofSig`；`AccountKeyFor`/`claimPayload` 对不含 `|` 的字段逐字节不变。

