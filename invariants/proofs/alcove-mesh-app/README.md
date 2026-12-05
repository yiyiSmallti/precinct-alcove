# alcove-mesh-app 证明与模型

本目录是 `invariants/alcove-mesh-app.md` 中“方法”一栏引用的全部证明脚本和模型规格。
所有命令都在本目录下运行；`<META>` 换成任意临时目录（TLC 的工作目录，避免在仓库里留下状态文件）。

| 文件 | 对应不变量 | 工具 | 结果 |
|---|---|---|---|
| `frame_len.py` | INV-C7 帧长度检查 | Z3（位向量） | 64 位：已证明；32 位：反例 n=0x80000000（CEX-C3） |
| `nonce.py` | INV-C8 nonce 对 seq 单射 | Z3（位向量） | 已证明 |
| `account_key.py` | INV-A6 / INV-A7 拼接编码单射 | Z3（字符串理论） | 一般情况 SAT（反例，CEX-A1/A2）；字段不含 `|` 时已证明（修复条件） |
| `MeshTrust.tla` + 4 个 `.cfg` | INV-T1 吊销最终性、INV-T2 降级最终性 | TLA+ / TLC | 原码（Fixed=FALSE）两条都被违反；建议修复（Fixed=TRUE）全部状态通过 |
| `DeviceSwitch.tla` + `DeviceSwitch.cfg` | INV-S4 静止时 activeClient 是活连接 | TLA+ / TLC | 违反（7 步轨迹，真实代码复现 CEX-S2） |
| `DeviceSwitch.tla` + `DeviceSwitch_Match.cfg` | INV-S3 过期切换不生效（client 属于 active 设备） | TLA+ / TLC | 有界穷举通过（26,297,663 个不同状态，深度 29） |
| `MeshTrust.tla` + `MeshTrust_Fixed.cfg` | INV-T1 + INV-T2，fix-B 修复后的代码 | TLA+ / TLC | 无违反（977 个不同状态） |
| `DeviceSwitchFixed.tla` + `DeviceSwitchFixed.cfg` | INV-S3 + INV-S4，fix-B 修复后的代码 | TLA+ / TLC | 有界穷举无违反（31,062,071 个不同状态，深度 28，约 8 分钟） |

## 运行

```sh
# Z3（需要 python3 的 z3-solver）
python3 -I frame_len.py
python3 -I nonce.py
python3 -I account_key.py

# TLC
TLC="java -XX:+UseParallelGC -cp /home/user/tools/tla2tools.jar tlc2.TLC -workers 4 -deadlock -noGenerateSpecTE"
$TLC -metadir <META>/a -config MeshTrust_RevokeIsFinal_FALSE.cfg    MeshTrust.tla   # 期望：Invariant RevokeIsFinal is violated（6 个状态）
$TLC -metadir <META>/b -config MeshTrust_RevokeIsFinal_TRUE.cfg     MeshTrust.tla   # 期望：No error（977 个不同状态）
$TLC -metadir <META>/c -config MeshTrust_DowngradeIsFinal_FALSE.cfg MeshTrust.tla   # 期望：Invariant DowngradeIsFinal is violated
$TLC -metadir <META>/d -config MeshTrust_DowngradeIsFinal_TRUE.cfg  MeshTrust.tla   # 期望：No error（977 个不同状态）
$TLC -metadir <META>/e -config DeviceSwitch.cfg       DeviceSwitch.tla   # 期望：Invariant ClientLiveWhenQuiet is violated（7 个状态）
$TLC -metadir <META>/f -config DeviceSwitch_Match.cfg DeviceSwitch.tla   # 期望：No error（约 4 分钟，2630 万个不同状态）

# fix-B 修复后的模型
$TLC -metadir <META>/g -config MeshTrust_Fixed.cfg    MeshTrust.tla          # 期望：No error（977 个不同状态）
$TLC -metadir <META>/h -config DeviceSwitchFixed.cfg DeviceSwitchFixed.tla   # 期望：No error（3106 万个不同状态，约 8 分钟）
```

`MeshTrust_Fixed.cfg` 与代码的对应：I2/C3 = `PeerStore.Touch`（只刷新已存在记录的连接元数据，不回写 Role、不新建）；
I4 = `handleInbound` 在 `m.mu` 下用 `stillTrustedLocked` 重新读信任库、按当前记录的 Role 登记会话；C4 = `storeOutbound` 同样在 `m.mu` 下重新核对。
代码里 I4/C4 的“读信任库 + 登记”在 `m.mu` 内，而 R2（`Peers.Remove`）、S1（`Peers.SetRole`）不持 `m.mu`、可能插在两者之间；
但 R3/S2 都要拿 `m.mu`、必在登记之后执行并关闭/降级该会话，所以这种交错等价于模型里 I4 先于 R2/S1 发生。
`DeviceSwitchFixed.tla` 是 `DeviceSwitch.tla` 的修复版：切换闭包只在连接仍活着时生效（`mesh` 先关闭 `rc.Done()` 再上报断开），
刷新闭包只在 activeClient 仍是同一条活连接时生效，“已在该设备”的短路要求连接活着。

`-deadlock` 关掉死锁检查：两个模型都是有限步的“各参与者跑完即停”，终态不是错误。

## 模型与代码的对应、抽象

### MeshTrust.tla（internal/mesh/manager.go、store.go）

只建模一个远端设备 d（不变量都是“对某个 d”的，多个设备之间互不影响）。四个并发参与者，
每个 PeerStore 方法内部持 `s.mu`、整体原子，所以算一步；Manager 方法拆成在不同锁区/阻塞点之间的步骤：

| 动作 | 代码 |
|---|---|
| R1 / R2 / R3 | `RevokePeer`（manager.go:651）：`Peers.MarkRevoked` → `Peers.Remove` → 在 `m.mu` 下删并关闭 `m.inbound[d]`、`m.outbound[d]` |
| S1 / S2 | `SetPeerRole`（manager.go:677）：`Peers.SetRole` → 在 `m.mu` 下改已登记会话的 `peer.Role` |
| I1 / I2 / I3 / I4 | `handleInbound`（manager.go:901）+ `authorizeInbound` 路径 1（已信任设备，manager.go:969-983）：`Peers.Get` 取快照 → `Peers.Upsert(快照)` → `sendServerAck`（网络写，阻塞点）→ 在 `m.mu` 下把会话（role=快照里的 role）登记进 `m.inbound` |
| C1 / C2 / C3 / C4 | `Connect`（manager.go:597-633）：`Peers.Get` → 拨号+握手（阻塞点）→ `Peers.Upsert(*peer)` → `storeOutbound` |

抽象掉的内容：LastSeen/DirectAddrs 等不参与授权的字段；网络失败分支（只会让轨迹更短）；
配对码与同账号路径（另由 CEX-M7、INV-M4 覆盖）；同一设备的多条会话（一条足以给出反例）。
`Fixed=TRUE` 是建议修复的模型：I4/C4 在 `m.mu` 下重新核对信任库，I2/C3 只更新已存在记录、不回写 Role。

TLC 最短反例（RevokeIsFinal，Fixed=FALSE）：R1 → I1（读到 full）→ R2（删除）→ R3（关会话，RevokePeer 返回）→ I2（Upsert 快照，记录复活）。
真实代码复现：`TestCex_RevokeVsAuthorizeInboundStress`（CEX-M10，无注入，纯竞态）与带闸门的确定性版本 `TestCex_RevokeDuringInboundHandshakeKeepsControl` / `TestCex_RevokeDuringConnectResurrectsPeer`。

### DeviceSwitch.tla（internal/shell/devices.go）

| 动作 | 代码 |
|---|---|
| ReqLocal | `switchToDeviceLocked("")`（devices.go:178-186）：`switchGen++`，恢复本地 |
| ReqSwitch(d) | `switchToDeviceLocked(d)`：`switchGen++`；已在 d 且 `activeClient≠nil` 直接返回（:187）；否则起 goroutine：`Manager.Connect`（已有出站连接复用）+ `MethodSnapshot` |
| Refresh | `refreshActiveRemote`（:603）：捕获当前 `activeClient`，goroutine 取快照，闭包只检查 `activeID == rc.DeviceID` |
| Complete(w) | goroutine 的 RPC 返回（连接当时还活着才成功；失败闭包不改 active/client，模型里直接丢弃） |
| Post(w) | goroutine 调 `s.post(...)`：与 RPC 返回之间可插入别的事件 |
| Drop(c) | 连接断开：`Serve` 结束 → `OnPeerConnected(dev,false)` → `OnMeshPeerConnected`（:593）入队闭包 `if activeID == dev { activeClient = nil }`（不看是哪条连接） |
| Deliver | UI 线程（`Shell.Post` 的 FIFO 队列）执行队首闭包 |

抽象掉：快照内容、错误提示、视图 map 交换（INV-S1 用真实代码测）；常量上界 Devs={L,A,B}、MaxGen=4、MaxConn=3、MaxRefresh=2。
INV-S3 的“已证明”只对这一有界模型成立。

TLC 最短反例（ClientLiveWhenQuiet）：ReqSwitch(A) 建连 1 → Complete（快照返回）→ Drop(1)（断开闭包入队，此时 active 还是 L）→ Post（切换闭包入队）
→ Deliver（断开闭包：active≠A，无动作）→ Deliver（切换闭包：gen 一致，active=A、client=已断开的 1）。
真实代码复现：`TestCex_SwitchAppliesDeadClient`（CEX-S2），用可控的 `Shell.Post` 把切换 goroutine 停在 RPC 返回之后、`s.post` 之前（合法调度），在此期间 `Disconnect`。
