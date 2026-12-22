# Alcove 打洞协调、转发与账号目录服务：协议 `alcove-signal/1`

状态：服务端已实现（本目录）：打洞信令已部署；转发（第 7 节）随本次改动上线。客户端（Go 的 `internal/mesh`、Swift 的 `mobile/AlcoveKit`）还没有做。设计背景见 `docs/mesh-nat-traversal.md` 第 8 节。

## 1. 它做什么，不做什么

- **做**：手机想连家里的电脑时，帮两边交换一次地址：各自的候选地址列表（加密的）和服务看到的公网 IP。交换完手机就断开，两边自己打洞，直接用 UDP / QUIC 连，之后照常跑 `alcove-e2ee/1` 握手。
- **同一账号的设备互相找到**（第 8 节）：登录后，各设备能列出本账号现在在线的电脑（名片是加密的），不扫码就能按下面的流程连过去。服务只是目录，信任仍由电脑在端到端握手里决定。
- **打不通时转发**（第 7 节）：手机证明配过对之后，服务可以在手机和这台电脑之间转发它们端到端加密的字节流，服务看不到内容。先打洞，打不通才转发。
- **不做**：不做 STUN（见第 9 节），不保存日志，不解析任何密文。信令连接上服务只转这几条消息：手机的 `punch` 变成发给电脑的 `offer`，电脑的 `answer` 原样回给手机（每条不超过 8 KiB 的密文）、协商后的双向 `ice` 候选（第 5.1 节），以及第 7 节的 `relay`（只含服务自己生成的会话 id 和令牌）。
- **外网开关**。电脑取得账号组密钥后自动登记，用户可在设备设置中关闭。手机在发起连接时使用协调服务。

地址：`wss://signal.precinct.cloud`。部署在 Cloudflare（Worker `alcove-signal` 加 Durable Object `Rendezvous`），只开自定义域名，不开 `workers.dev`（国内连不上）。

## 2. 派生

所有派生只用电脑的 Ed25519 身份密钥。`pub` 是 32 字节公钥，`seed` 是 32 字节私钥种子（Go 的 `ed25519.PrivateKey.Seed()`）。`L(name)` 表示 ASCII 串 `"alcove-signal/1 " + name` 后接一个 `0x00` 字节，`‖` 表示字节拼接。

| 名字 | 计算 | 谁能算 | 用途 |
|---|---|---|---|
| `rid` | `hex(SHA256(L("rid") ‖ pub))`，64 个小写十六进制字符 | 电脑、配过对的手机 | 会合标识，服务按它找到电脑 |
| `authKey` | `SHA256(L("auth") ‖ pub)` | 电脑、配过对的手机；服务从电脑登记里拿到 | 手机证明自己配过对 |
| `sealKey` | `SHA256(L("seal") ‖ pub)` | 电脑、配过对的手机；**服务算不出** | 加密候选地址 |
| 信令密钥 | Ed25519 私钥，种子 = `SHA256(L("sign") ‖ seed)` | 只有电脑 | 电脑证明自己拥有这个 `rid` |

为什么不让服务知道设备 id 和公钥：步骤 0 的敲门密钥（`docs/mesh-nat-traversal.md` 第 3 节）就是从公钥派生的，扫描器不知道公钥就敲不开 29443。如果协调服务存着每台在线电脑的「公网 IP + 公钥」，这份名单一旦泄露，敲门就形同虚设。所以服务只看到 `rid`（公钥的哈希）、`authKey`（另一个哈希）和单独派生的信令公钥，从这几样都推不出 `pub`，也就推不出敲门密钥和 `sealKey`。

`rid` 是稳定的：同一台电脑每天都是同一个 `rid`。文档 8.4 节提过「按设备对、每天轮换的会合标识」，这一版没做：那要求电脑为每台配过对的手机各登记一个标识，而服务看得到公网 IP，本来就能把它们关联起来，得到的隐私收益有限。

## 3. 连接

两个端点，都是 WebSocket，只收文本帧，每帧是一个 JSON 对象：

```
GET wss://signal.precinct.cloud/v1/desktop?rid=<rid>
GET wss://signal.precinct.cloud/v1/phone?rid=<rid>
```

连上后服务先发：

```json
{"t":"hello","v":1,"nonce":"<base64，32 字节>","ip":"<服务看到的你的公网 IP>"}
```

`nonce` 每条连接随机生成，下面的签名和 MAC 都要覆盖它，所以截获的消息不能拿到别的连接上重放。`ip` 是 TCP 连接的来源地址（端口没有意义）；有 IPv6 时它就是这台设备的全局 IPv6 地址，可以直接当候选地址的 IP 用。

二进制字段一律用**标准 base64，带填充**（Go 的 `base64.StdEncoding`，Swift 的 `Data.base64EncodedString()`）。

## 4. 电脑端

1. 用户打开开关、允许远程控制打开时，连 `/v1/desktop?rid=<rid>`。
2. 收到 `hello` 后 10 秒内发：

   ```json
   {"t":"register","sigKey":"<信令公钥，32 字节>","authKey":"<32 字节>","sig":"<64 字节>","relay":true}
   ```

   `sig = Ed25519Sign(信令私钥, L("register") ‖ nonce ‖ rid（64 字节 ASCII）‖ authKey)`。`relay` 可选，`true` 表示这台电脑接受转发会话（第 7 节），不签名（它只决定服务给不给它发 `relay` 消息）。
3. 服务回 `{"t":"registered","ttl":86400}`。`ttl` 秒后服务以 `expired` 关闭连接，电脑重连即可。
4. 保活：每 50 秒左右发文本帧 `ping`（不是 JSON），服务回 `pong`。这由运行时直接应答，不唤醒 Durable Object，空闲的电脑几乎不花钱。150 秒没有 `ping` 的电脑被当成掉线（下一个手机来时关掉它，错误码 `stale`）。
5. 收到 `{"t":"offer","sid":"<16 字节>","sealed":"<…>","ip":"<手机的公网 IP>"}` 时：
   - 先按第 6 节打开 `sealed`。**打不开、`ts` 不新鲜（与本机时间相差超过 120 秒）或 `sid` 最近用过，就什么也不做**，不能向里面的任何地址发包（`docs/mesh-nat-traversal.md` 的 INV-R5）。
   - 准备自己的候选地址，回 `{"t":"answer","sid":"<同一个 sid>","sealed":"<…>"}`，然后开始向手机的候选地址发探测包（次数和时长有上限，见文档 6.3 节）。
   - 不想接受（比如设备已被吊销）就不回；手机 15 秒后超时。
6. 收到 `{"t":"relay","sid","token","ip"}` 时，15 秒内用这把令牌加入转发会话（第 7.2 节）。不想接受就不加入，会话 15 秒后作废。收到不认识的 `t` 忽略。
7. 断线重连：指数退避加随机抖动（0.5 秒起，最长 60 秒，每次乘 0.5–1.5 的随机数）。服务重新部署时所有电脑同时掉线，没有抖动会挤在同一秒重连。

**登记绑定（先到先得）**：一个 `rid` 第一次登记时，服务记下它的信令公钥。之后只有同一个信令公钥能在这个 `rid` 上登记，别的密钥得到 `conflict`。最后一次登记满 30 天后绑定作废，由别的密钥登记也行。抢注要先知道 `rid`，而 `rid` 只有知道 `pub` 的人能算。就算有人抢注了，手机打洞后跑的 `alcove-e2ee/1` 握手也会失败：抢注者能做的只是让这台电脑连不上（拒绝服务），读不到也改不了任何东西。

**同一 `rid` 只留一条**：新的登记成功后，旧的连接以 `replaced` 关闭。所以一台电脑不要同时开两条。

## 5. 手机端

1. 要连的电脑打开了协调服务（手机怎么知道，由控制面告诉它，是客户端的事），并且局域网、已知地址都连不上时，连 `/v1/phone?rid=<rid>`。
2. 收到 `hello` 后发：

   ```json
   {"t":"punch","sid":"<16 字节随机>","proof":"<32 字节>","sealed":"<…>"}
   ```

   `proof = HMAC-SHA256(authKey, L("punch") ‖ nonce ‖ sid)`。
3. 成功时收到 `{"t":"answer","sid":"…","sealed":"…","ip":"<电脑的公网 IP>"}`，未协商 Trickle ICE 时服务随即以 1000 关闭连接。手机打开 `sealed`（第 6 节），开始打洞。
4. 失败时收到 `{"t":"error","code":"unavailable"}`。电脑没登记、不在线、`proof` 不对、电脑在等待中掉线，**都是这一个错误码**，陌生人分不出「这台电脑存在但不在线」和「不存在」。
5. 整条连接最长 15 秒，超时得到 `timeout`。
6. 要转发而不是打洞时，把第 2 步的 `punch` 换成 `relay`（第 7.2 节）。

手机不保持长连接，用完就断，不在后台连。

### 5.1 Trickle ICE

服务在 `hello` 中声明 `trickle: true`，与桌面是否在线无关。桌面在 `register` 时声明支持，手机仅在 WebRTC 的 `punch` 上请求。服务验证配对证明后，若桌面不支持则返回 `legacy`，手机在剩余超时内重新连接一次，使用完整 SDP。旧服务不声明该能力时直接用完整 SDP。

协商成功时 `offer` 和 `answer` 都带 `trickle: true`。双方先交换不含候选的 SDP，手机缓存本地候选到收到 answer 为止。随后使用同一连接双向转发 `{"t":"ice","sid":"…","sealed":"…"}`。密文沿用第 6 节的封装，按方向分别使用 `ice-up`（手机发）和 `ice-down`（电脑发），绑定同一 sid。单一数据通道的候选放在 `sdp` 字段里，空或省略表示收集结束。

每个 sid 每方向最多 16 条，每条密文最多 2048 字节。手机只能向自己的 sid 发送，计数和截止时间跨休眠保留。通道打开即关闭手机信令，最长仍为从连接开始计的 15 秒。普通 QUIC 打洞和转发协商均保持原流程。

## 6. `sealed`：加密的候选地址

服务不解析它，只检查是 base64、offer 和 answer 解码后 1 到 8192 字节。格式由两端约定，如下：

```
sealed = iv（12 字节随机）‖ AES-256-GCM(sealKey, iv, 明文, aad)（含 16 字节标签）
aad    = L("offer") ‖ rid（64 字节 ASCII）‖ sid      （手机发的）
       = L("answer") ‖ rid ‖ sid                     （电脑发的）
明文   = {"v":1,"ts":<unix 秒>,"addrs":["203.0.113.7:41641","[2001:db8::7]:41641","192.168.1.20:41641"]}
```

- `addrs` 最多 8 个，`IPv4:端口` 或 `[IPv6]:端口`，都是本端打洞用的那个 UDP 套接字的地址：STUN 得到的外部 IPv4 地址和端口、全局 IPv6、局域网地址。
- 以后要加字段（比如 QUIC 证书指纹）就往明文里加，服务不用改。
- `aad` 里的方向标签让一条 `offer` 不能被当成 `answer` 回放。
- 两端都要检查 `ts`（±120 秒）并记住最近见过的 `sid`。

## 7. 转发（relay）：打洞失败时的退路

打洞打不通时（对称 NAT、4G/5G 的运营商级 NAT、Clash/mihomo 的 TUN 加 fake-IP 等），手机可以让服务在它和电脑之间转发。转发的是两端 `alcove-e2ee/1` 握手之后的密文字节流，服务看不到内容，跟用户自己的中继一样（`internal/mesh/relay` 是 TCP 拼接，这里是 WebSocket 拼接）。顺序是**先打洞，打不通再转发**；两者共用外网连接开关。

### 7.1 为什么不升版本

转发是 `alcove-signal/1` 上的**增量**：新端点 `/v1/relay`、`register` 里一个可选字段、两条新消息。已有的 `punch` / `offer` / `answer` 一个字节都没变，`hello` 里仍是 `"v":1`。服务只给在 `register` 里说了 `"relay":true` 的电脑发转发请求，所以不认识转发的电脑永远收不到 `relay` 消息；不认识转发的手机不会去要。从这一版起，客户端收到不认识的 `t` 要忽略（不是断开），以后的增量就都不用升版本。

转发会话放在电脑原来的那个 Durable Object 里（按 `rid`），不是每个会话另开一个对象：「每台电脑最多几个会话」只在一个对象里数得清，加入令牌也不用离开这个对象。代价是同一台电脑的会话共用一个对象的 128 MB 内存和单线程，按下面的上限（每台最多 2 个会话、每帧最多 64 KiB、不缓存）够用。

### 7.2 流程

1. **手机要一个会话**：连 `/v1/phone?rid=<rid>`，收到 `hello` 后发

   ```json
   {"t":"relay","proof":"<32 字节>"}
   ```

   `proof = HMAC-SHA256(authKey, L("relay") ‖ nonce)`。跟 `punch` 一样，电脑没登记、不在线、`proof` 不对都回 `unavailable`；电脑在线但没开转发回 `no_relay`；这台电脑已经有 2 个会话（含还没加入的）回 `busy`。一条手机连接只能发一条 `punch` 或一条 `relay`。
2. **服务发令牌**：生成会话 id `sid`（16 字节随机，32 个小写十六进制字符）和两把各 32 字节的随机令牌（64 个十六进制字符），只存令牌的 SHA-256。

   - 给手机：`{"t":"relay","sid":"<hex>","token":"<hex>"}`，随即以 1000 关闭这条信令连接。
   - 给电脑（在它的信令连接上）：`{"t":"relay","sid":"<hex>","token":"<hex>","ip":"<手机的公网 IP>"}`。

   这里用十六进制，因为它们要放进 URL。
3. **两边加入**，都在发令牌后 **15 秒内**：

   ```
   GET wss://signal.precinct.cloud/v1/relay?rid=<rid>&sid=<sid>&token=<自己的 token>
   ```

   令牌不对、用过、过期、会话不存在，都是 HTTP `403`，不区分；格式不对是 `400`。每把令牌只能用一次。先到的一方等着，不要发数据。
4. **两边都到了**：服务给两边各发一个文本帧 `{"t":"ready"}`。之后：

   - 双方只发**二进制帧**，服务原样转给对方。帧边界没有意义，就是一条字节流（跟 TCP 一样），上面直接跑 `alcove-e2ee/1`：手机发 ClientHello（**带敲门字段 `k`**，电脑要把转发来的连接当作公网来源，没有 `k` 就关），之后照常。电脑把它交给跟 TCP 入站同一条路径（`handleInbound` → `authorizeInbound`），所以配对、吊销、角色检查都不变。
   - 保活：每 30 秒发文本帧 `ping`，服务回 `pong`（运行时直接应答，不唤醒对象，也不算进转发流量）。除 `ping` 以外的文本帧都是错误。
   - 任何一边关闭连接，服务就关掉另一边（`peer_closed`），并删掉会话。要再连就重新从第 1 步要一个。
5. 电脑的信令连接断了不影响已经在跑的转发会话。

建议的时机（给客户端的，不是服务的要求）：手机先打洞；从收到电脑的 `answer` 算起 3 秒左右没打通，就并行要转发。信令和 STUN 本身可能就要几秒，不从开始连接算，但总共不超过 7 秒。走上转发以后，手机隔几秒到几分钟再打几次洞（只打洞，不要转发），打通了就换过去。

### 7.3 写法：攒批

Cloudflare 按收到的 WebSocket 消息计费（每 20 条算 1 次请求），所以**客户端要攒批**：把要写的字节先放进缓冲，满 16 KiB 或第一个字节等了 10–20 ms 就作为一帧发出，单帧不超过 64 KiB。不要每次 `Write` 发一帧。终端回显这类交互流量，20 ms 的延迟感觉不到。服务自己不合并帧：它收到的每一条都已经计费了，合并只能在发送端做。

### 7.4 上限

转发是给远程终端用的（平均每秒几 KB，偶尔突发到 1 MB 左右），不是给屏幕流（第二期的屏幕走打洞，或用户自己的 UDP 中继）。

| 限制 | 值 | 超了怎么样 |
|---|---|---|
| 单帧 | 64 KiB | `too_large`，两边都关（1009） |
| 每个方向的字节速率 | 持续 64 KiB/s，突发 1 MiB（令牌桶） | `rate_limited`，两边都关 |
| 每个方向的帧速率 | 持续 50 帧/s，突发 500 帧 | 同上 |
| 每个会话的总字节（两个方向合计） | 256 MiB | `quota`，两边都关（1000） |
| 空闲（两个方向都没有数据） | 15 分钟 | `idle` |
| 单边失联（既没数据也没 `ping`） | 150 秒 | `stale` |
| 会话最长 | 12 小时 | `expired` |
| 加入期限 | 发令牌后 15 秒 | 已加入的一方收到 `timeout`，没加入的令牌作废 |
| 每台电脑同时的会话（含未加入的） | 2 | 要会话时回 `busy` |
| 每台电脑每分钟要会话的次数 | 6 | `rate_limited` |
| 加入请求，每来源地址 | 跟别的端点一样，60 次 / 分钟 | HTTP `429` |

超速是**关闭**，不是限流：字节流上丢掉一段会把加密帧弄坏，而服务又不能替发送端排队（不缓存是为了守住 128 MB 内存）。所以发送端要自己控制在上限以内；终端远远用不到。

空闲和失联由对象每 60 秒一次的检查发现，所以实际断开时间会比表里晚最多一分钟。

### 7.5 休眠和费用

- **信令**：电脑的长连接是可休眠的，`ping` 由运行时应答，空闲的电脑不占 Durable Object 时长。
- **转发**：会话两端的 WebSocket 也是可休眠的，但只要还有数据在走，对象就**一直醒着**，按醒着的时间计 Durable Object 时长（不论实际用了多少内存，都按 128 MB 计）。终端安静超过 10 秒左右对象会休眠；每 60 秒一次的检查会把它叫醒一下。转发会话越多，对象醒着的时间越长，这是转发的主要成本。
- 计数器（令牌桶、已转发字节）存在 WebSocket 附件里，休眠后不会丢。

**估算**（Cloudflare 2026 年底的大致价格，上线前要对照官网核对）：

- 免费套餐：每天 10 万次请求（WebSocket 收到的消息每 20 条算 1 次）、每天 13,000 GB·s 的 Durable Object 时长。
- Workers Paid（每月 5 美元）：每月含 100 万次 Durable Object 请求和 40 万 GB·s 时长，超出每百万请求 0.15 美元、每百万 GB·s 12.50 美元。Workers 不收出流量费。
- 假设一个用户每天经转发看终端 1 小时，攒批后平均每秒 3 帧（两个方向合计），对象整个小时都醒着：每用户小时约 10,800 条消息（540 次请求）和 3,600 s × 0.125 GB = 450 GB·s。
- 电脑的信令连接：假设 `ping` 的自动应答不计请求、不计时长（Cloudflare 文档说自动应答不唤醒对象；是否计入请求数要核对）。每台在线电脑每天约 1 次重连（24 小时会话）加偶尔的打洞，可以忽略。

| 每天经转发 1 小时的用户数 N | 每天的时长 | 每天的请求 | 免费套餐 | Workers Paid 每月（约） |
|---|---|---|---|---|
| 10 | 4,500 GB·s | 5,400 | 够用 | 5 美元（在包含额度内） |
| 25 | 11,250 GB·s | 13,500 | 接近时长上限 | 5 美元 |
| 100 | 45,000 GB·s | 54,000 | 不够（时长） | 约 5 + 12 = 17 美元 |
| 1,000 | 450,000 GB·s | 540,000 | 不够 | 约 5 + 164 = 170 美元 |

时长才是瓶颈，请求数不是。免费套餐大约撑得住**每天 25–30 个用户小时**的转发；超了以后当天剩下的请求会失败（转发和打洞信令都会受影响），第二天恢复。真有一定用户量，应当换 Workers Paid，成本大约是**每个转发的用户小时 0.6 美分**。如果终端大多数时间是安静的（对象能休眠），实际会低很多；如果有人用它传大文件，会撞上 64 KiB/s 和 256 MiB 的上限被断开。

## 8. 账号组：同一账号的设备不扫码就能找到彼此

取得签名设备证明与组密钥后，桌面端在登录、启动及重新登记时列出同账号电脑，在线时定期刷新。优先复用已建立的端到端加密连接，必要时按第 4–7 节打洞或转发。用户关闭外网连接后不再自动登记。局域网发现通过独立的加密组播运行。

目录只提供候选设备。首次互连时，两台电脑核对账号证明、设备签名和公钥。撤销记录优先于目录，自动发现不能恢复已撤销的信任或提高已有权限。

### 8.1 组秘密 `S` 从哪来

`AccountKey` 按 `auth.AccountKeyFor(provider, issuer, subject)` 计算，不能直接用作秘密。邮箱和第三方登录都使用认证服务按账号签发的组秘密。保留旧版 `AccountSecret` 的设备重新登录后改用签发的密钥。

第三方登录调用认证服务的 `POST /v1/account/verify`。请求含登录平台、授权凭据、设备 ID 和设备公钥。服务仅向已知平台或管理员配置的端点验证身份，按平台返回的用户标识确定账号。响应含 `user`、`accountKey`、`attestation` 和第 8.1.1 节的 `groupSecrets`。登录令牌不进入协调服务、信任库或新登录的设备间握手。

第三方设备证明标记 `federated: true`，签名内容为 `alcove-account-attest-v1|issuer|accountKey|deviceId|devicePubKey|issuedAt|expiresAt`。验证方使用本机配置的认证服务公钥。刷新路径为 `/v1/account/group-secret`，设备持有证明和组密钥轮换沿用邮箱流程。

部署时先更新认证 Worker 并配置签名密钥及 `GROUP_KEY`。自定义 OIDC 使用 `OIDC_USERINFO` 配置从颁发者到 HTTPS UserInfo 端点的 JSON 映射。企业微信可通过 Worker 密钥 `WECOM_CORP_SECRETS` 配置 CorpID 到应用密钥的 JSON 映射。平台未返回企业标识时，服务只接受用所配置企业凭据兑换的身份。不得将这些密钥写入仓库。

认证服务掌握账号标识和组秘密，协调服务只得到组标识和密封名片。合并两个服务的数据可能关联出用户的在线设备。发生密钥泄露时按第 8.1.2 节轮换。

#### 8.1.1 邮箱认证服务发组秘密

服务端密钥 `K` 存在 `auth.precinct.cloud` 的 Worker 密钥 `GROUP_KEY` 里，格式 `<kid>:<base64>`：`kid` 是 1–16 个小写字母、数字或 `-`，密钥解码后至少 32 字节。

```
S = HMAC-SHA256(K, "alcove-email-group/1" ‖ 0x00 ‖ kid ‖ 0x00 ‖ AccountKey（64 字节小写十六进制 ASCII）)
```

`S` 是 32 字节，之后按 8.2 节算 `gid`、`groupKey`、`groupSealKey`，跟口令派生的 `S` 完全一样处理。`kid` 进了 HMAC，所以换密钥就换组。

**两种拿法**，返回的都是：

```json
"groupSecrets": [
  {"kid":"k2","secret":"<base64，32 字节>","issuedAt":<unix 秒>,"signature":"<base64>"},
  {"kid":"k1", …}
]
```

第一项是当前密钥，第二项（只在轮换期间有）是上一把。`signature` 是认证服务的 Ed25519 签名（跟设备证明同一把签名密钥，公钥在 `/.well-known/alcove-auth.json`），签的是：

```
alcove-email-group-v1|<issuer>|<AccountKey>|<deviceId>|<devicePubKey>|<kid>|<hex(SHA256(secret))>|<issuedAt>
```

它跟设备证明一样绑在这台设备（`deviceId`、`devicePubKey`）上，客户端按验证设备证明的同一套代码验证它，确认秘密确实出自这个认证服务、发给的是自己。`S` 本身对同一账号的所有设备都相同（这正是它的用处），所以它不是只有这台设备能用的东西；它的保护在于只交给验证过邮箱的设备，以及客户端只把它存在系统钥匙串里。

1. **验证码通过时**：`POST /v1/email/verify` 的返回里多一个 `groupSecrets`。旧客户端忽略这个字段。
2. **已经绑定过的设备，不用再收验证码**：

   ```
   POST https://auth.precinct.cloud/v1/email/group-secret
   {"attestation":<之前拿到的设备证明，原样>,"ts":<unix 秒>,"signature":"<base64>"}
   ```

   `signature = Ed25519Sign(设备私钥, "alcove-email-group-fetch-v1|" ‖ issuer ‖ "|" ‖ deviceId ‖ "|" ‖ ts)`。服务检查：设备证明是自己签的、没过期、`AccountKey` 与邮箱对得上；`ts` 与服务器时间相差不超过 300 秒；签名对得上证明里的 `devicePubKey`。都通过时返回 `{"issuer","accountKey","groupSecrets":[…]}`，否则 `401`。0.1.41/0.1.42 时绑定的邮箱设备用这个拿到 `S`，不用重新登录。

**失败关闭**：`GROUP_KEY` 没设、格式不对或太短时，`/v1/email/verify` 照常登录、照常发设备证明，只是**不带** `groupSecrets`；`/v1/email/group-secret` 回 `503`。认证服务永远不会用一个缺失或弱的密钥发秘密。客户端拿不到 `S` 时，邮箱账号就暂时不能用账号组，其他功能不受影响。

**客户端什么时候取**：登录时拿到就存；之后每天调用一次 `/v1/email/group-secret`（以及设备证明续期时），`kid` 变了就换组（8.1.2）。

#### 8.1.2 轮换密钥

1. 在认证服务上把旧值移到 `GROUP_KEY_PREVIOUS`，生成新的 `GROUP_KEY`（新 `kid`）。
2. 轮换期间两把都发。**电脑**只登记当前那个（列表第一项）的 `gid`，`kid` 一变就在信令连接上重发 `group`（服务允许换组，8.3 节）；**列名单的设备**两个 `gid` 都列、合并结果（按 `rid` 去重），这样还没换过去的电脑也找得到。
3. 等所有电脑都换过去（客户端每天刷新一次，所以至少留 7 天；要照顾很久没开机的电脑，就留到设备证明的有效期 30 天），删掉 `GROUP_KEY_PREVIOUS`。旧组没有成员后，协调服务自动删掉它（8.5 节）。

怀疑密钥泄露时不要等：直接换新 `GROUP_KEY`、**不设** `GROUP_KEY_PREVIOUS`，旧 `S` 立即作废，电脑在下一次刷新时进新组。名片、组标识都换了，泄露的密钥不再能找到任何电脑（已经从旧名单拿到的公钥还在对方手里，这跟丢了配对码一样，只能靠敲门以外的握手授权兜底）。

#### 8.1.3 第一次设置（认证服务的管理员做）

认证服务 `services/email-auth-worker` 没有自动部署，合并后要手动部署。

```bash
cd services/email-auth-worker
printf 'k1:%s' "$(openssl rand -base64 32)" | npx wrangler secret put GROUP_KEY
npx wrangler deploy
```

不需要 GitHub secret：密钥只存在 Cloudflare 上，不要存到别处，也不要写进仓库。轮换时（8.1.2）：

```bash
npx wrangler secret put GROUP_KEY_PREVIOUS   # 粘贴当前 GROUP_KEY 的值（kid:base64）
printf 'k2:%s' "$(openssl rand -base64 32)" | npx wrangler secret put GROUP_KEY
```

过了轮换期：

```bash
npx wrangler secret delete GROUP_KEY_PREVIOUS
```

Cloudflare 控制台里看不到已存密钥的值，所以「粘贴当前值」要求管理员在生成时就把它存进自己的密码管理器。没有保存的话，就按「怀疑泄露」的做法直接换，不设 `GROUP_KEY_PREVIOUS`：代价只是电脑在下一次刷新前列不出来。

### 8.2 派生

`S` 按 8.1 节选（新登录统一用认证服务发的组秘密），`L(name)` 同第 2 节：

| 名字 | 计算 | 服务知道吗 | 用途 |
|---|---|---|---|
| `gid` | `hex(SHA256(L("group") ‖ S))`，64 个小写十六进制字符 | 知道 | 组标识，服务按它找到组 |
| `groupKey` | `SHA256(L("group-auth") ‖ S)` | 电脑登记组时交给它 | 列出设备前证明自己是这个账号的 |
| `groupSealKey` | `SHA256(L("group-seal") ‖ S)` | **不知道** | 加密名片 |

服务从 `gid` 和 `groupKey` 推不出 `S`，也就推不出口令、`AccountKey` 和邮箱。口令派生的 `S`：口令很弱时，知道你邮箱的服务方可以离线猜口令，这跟今天 `AccountMAC` 面对的风险一样，设置页要提醒用户别用太短的口令。认证服务发的 `S`：见 8.1 节的「代价」。

### 8.3 电脑：把自己列进组

登记成功（`registered`）以后，在同一条信令连接上发：

```json
{"t":"group","gid":"<hex>","groupKey":"<base64，32 字节>","card":"<base64>"}
```

- `card` 是密封的名片，解码后 1 到 512 字节：

  ```
  card = iv（12 字节随机）‖ AES-256-GCM(groupSealKey, iv, 明文, aad)（含 16 字节标签）
  aad  = L("card") ‖ gid（64 字节 ASCII）‖ rid（64 字节 ASCII）
  明文 = {"v":1,"deviceId":"<设备 id>","name":"<设备名>","pub":"<Ed25519 身份公钥，base64>","ts":<unix 秒>}
  ```

  以后要加字段（比如是否接受转发）往明文里加，服务不用改。
- 服务回 `{"t":"grouped","ok":true}`。失败时是 `{"t":"grouped","ok":false,"code":"conflict"}`（这个 `gid` 已经用别的 `groupKey` 登记着，说明 `S` 不一样：口令不同）或 `"full"`（组里已经有 16 台）。**失败不断开**：电脑仍然登记着，配过对的设备照常能连。这里不用 `error`，因为已发布的客户端把信令连接上的 `error` 当成要重连。
- 再发一次 `group` 就是更新名片（改了设备名）或换组（换了账号或口令）；每台电脑每分钟最多 6 次。
- 名单跟着登记走：信令连接断开、被新的登记顶替（`replaced`）、24 小时到期（`expired`）、掉线（`stale`），这台电脑就从组里拿掉。重连登记后要重新发 `group`。
- 只有电脑登记组。手机是控制方，不被别人连，不进组。

### 8.4 任何一台本账号设备：列出组

```
GET wss://signal.precinct.cloud/v1/group?gid=<gid>
```

服务先发 `{"t":"hello","v":1,"nonce":"<base64>","ip":"…"}`，10 秒内回：

```json
{"t":"list","proof":"<base64，32 字节>"}
```

`proof = HMAC-SHA256(groupKey, L("list") ‖ nonce)`。成功时收到下面这条，随即以 1000 关闭：

```json
{"t":"members","members":[{"rid":"<hex>","card":"<base64>"}, …]}
```

组不存在、没有成员、`proof` 不对，都是同一个 `{"t":"error","code":"unavailable"}`，外人分不出「这个组存在」和「不存在」。

拿到名单后，对每一项：

1. 用 `aad = L("card") ‖ gid ‖ rid` 打开 `card`；打不开的跳过（服务换了名片或者是别的口令登记的）。
2. 检查 `hex(SHA256(L("rid") ‖ pub)) == rid`，不等就跳过。
3. 跳过自己的 `rid`。
4. 从 `pub` 算出第 2 节的 `authKey`、`sealKey`，就能按第 5 节打洞、第 7 节转发，跟扫过码的设备一样。握手时 `requireAccountProof` 为真（`dialAndHandshake` 的账号模式），对方不是同一账号就失败。

**为什么手机用 `authKey` 就够了**：`authKey` 只证明「知道这台电脑的公钥」，过去只有扫过码的设备知道；现在同一账号的设备通过打开名片也知道了。这正是账号成员关系授予的东西。真正的授权（让不让这台设备连、给什么角色）在电脑的握手里，不在服务上。

### 8.5 上限

| 限制 | 值 | 超了怎么样 |
|---|---|---|
| 每组成员（同时登记的电脑） | 16 | `grouped` 回 `ok:false, code:"full"` |
| 名片 | 解码后 512 字节 | `bad_request`（协议错误，断开） |
| 每台电脑发 `group` | 6 次 / 分钟 | `rate_limited` |
| 每组 `list` | 30 次 / 分钟（含证明错误的） | `rate_limited` |
| 每来源地址打开 `/v1/group` | 60 次 / 分钟，跟别的端点分开计 | HTTP `429` |
| `list` 期限 | 连上后 10 秒 | `timeout` |

组的存储只有「`groupKey`、每个成员的 `rid`、名片、到期时间」。最后一个成员离开时整个组的存储都删掉，所以没有长期留存；下一台电脑再登记时由它重新定下 `groupKey`。

### 8.6 兼容

- 已发布的 0.1.41、0.1.42 不发 `group`、不连 `/v1/group`，服务对它们的行为一个字节都没变。它们的信令读循环本来就忽略不认识的 `t`。
- 新的 Durable Object 类 `Group` 需要一次存储迁移（`wrangler.jsonc` 的 `v2`，只新增类，不动 `Rendezvous` 的数据），`wrangler deploy` 时自动执行。

## 9. STUN

信令服务不做 STUN。桌面可另行配置独立的 IPv4 Binding 服务，地址仅经已认证的加密会话提供给可完全控制的手机，见 `docs/mesh-nat-traversal.md`。默认保留 Cloudflare 的公共 STUN：`stun.cloudflare.com:3478`（UDP，RFC 5389 Binding）。这个服务本来就跑在 Cloudflare 上，Cloudflare 已经看得到连进来的 IP，用它的 STUN 不会多出一个第三方。

- 电脑：打洞前从打洞用的那个 UDP 套接字发一个 Binding 请求，拿到外部 IPv4 地址和端口，放进 `addrs`。
- 手机：同样从打洞用的 UDP 端口发，Wi-Fi 和 4G/5G 都做。iOS 上 STUN 和探测用同一个 POSIX 套接字（Network.framework 不许两个连接共用本地端口），哪个地址先通，就关掉套接字，由 QUIC 接着用这个端口。IPv6 不需要 STUN（文档 9.4 节）。
- 想判断 NAT 类型，可以从同一个本地端口分别问 `stun.cloudflare.com` 的两个解析结果，比较外部端口。

## 10. 错误码和限制

服务出错时先发 `{"t":"error","code":"…"}` 再关闭连接。

| `code` | 关闭码 | 意思 |
|---|---|---|
| `bad_request` | 1008 | 格式不对、字段长度不对、信令连接上的二进制帧、当前状态下不允许的消息（手机发第二条、未登记的电脑发 `answer`、转发会话 `ready` 之前发数据、转发会话里发 `ping` 以外的文本帧等） |
| `too_large` | 1009 | 信令帧超过 2048 字节，或转发帧超过 64 KiB |
| `rate_limited` | 1008 | 这个 `rid` 上的 `punch`、`relay` 或 `register` 太频繁，或转发会话超速 |
| `bad_signature` | 1008 | `register` 的签名不对 |
| `conflict` | 1008 | 这个 `rid` 绑定了别的信令公钥 |
| `unavailable` | 1008 或 1000 | 见第 5 节 |
| `timeout` | 1000 | 电脑 10 秒内没登记，或手机 15 秒内没完成 |
| `expired` | 1000 | 电脑的会话满 24 小时 |
| `replaced` | 1000 | 同一 `rid` 有了新的登记 |
| `stale` | 1000 | 电脑 150 秒没有 `ping`；或转发会话的一边 150 秒既没数据也没 `ping` |
| `no_relay` | 1008 | 电脑没有在 `register` 里开转发 |
| `busy` | 1008 | 这台电脑已经有 2 个转发会话 |
| `peer_closed` | 1000 | 转发会话的另一边走了 |
| `quota` | 1000 | 转发会话满 256 MiB |
| `idle` | 1000 | 转发会话 15 分钟没有数据 |

转发会话里的 `timeout` 是另一边 15 秒内没加入，`expired` 是会话满 12 小时。`/v1/group` 上的 `unavailable`、`rate_limited`、`timeout` 见第 8.4、8.5 节；电脑登记组失败不是 `error`，而是 `grouped` 里的 `ok:false`（8.3 节）。

升级请求阶段的 HTTP 错误：`400`（`rid`、`gid`、`sid` 或 `token` 格式不对）、`403`（转发会话加入不了，见 7.2 节）、`404`（路径不对）、`426`（不是 WebSocket）、`429`（来源地址连接太频繁，或这台电脑同时有 4 个手机在等）。

| 限制 | 值 | 在哪 |
|---|---|---|
| 新连接，每来源地址（IPv6 按 /64）每角色 | 60 次 / 分钟（按 Cloudflare 机房分别计） | Worker，Rate Limiting 绑定 |
| `punch`，每 `rid` | 12 次 / 分钟（含证明错误的） | Durable Object，内存 |
| `register`，每 `rid` | 6 次 / 分钟 | 同上 |
| `relay`，每 `rid` | 6 次 / 分钟（含证明错误的） | 同上 |
| 转发会话 | 见 7.4 节 | Durable Object，附件 |
| 同时等待的手机，每 `rid` | 4 | 同上 |
| 帧大小 | 2048 字节 | 同上 |
| `sealed` | 解码后 1024 字节 | 同上 |
| 电脑登记期限 / 会话长度 / 掉线判断 | 10 秒 / 24 小时 / 150 秒 | 同上 |
| 绑定保留 | 最后一次登记后 30 天 | Durable Object 存储 |

每 `rid` 的计数只在内存里。对象只有空闲一阵后才会被移出内存，所以有人持续刷的时候计数一直在；移出后计数清零，无害。

## 11. 服务能看到什么

- 电脑在线时的公网 IP（IPv4 或 IPv6，取决于它用哪个连过来）、上线和掉线时间、`rid`、信令公钥、`authKey`。
- 手机连过来时的公网 IP，它要连哪个 `rid`，什么时候，成没成功（有没有 `answer`）。
- 走转发时：两边的公网 IP、会话开始和结束的时间、每个方向转发了多少字节、多少帧、什么时候。
- 用账号组时：一个不可逆的组标识 `gid`，哪几台电脑（`rid`）同属一个组、各自什么时候在组里，名片的大小，以及谁（IP）什么时候列过这个组。也就是说，服务能把同一个人的几台电脑关联起来，但不知道这个人是谁。
- **看不到**：设备 id、设备名、账号（邮箱、GitHub/Google 账号、`AccountKey`）、信任口令、Ed25519 身份公钥、名片内容、`sealed` 里的候选地址（含局域网地址）、两端之间传的任何内容（打洞直连时根本不经过它；转发时经过它的是 `alcove-e2ee/1` 密文）。
- 服务只在 Durable Object 存储里存「`rid` → 信令公钥、`authKey`、最后登记时间」，30 天后删除；以及转发会话进行期间的「`sid` → 两把令牌的哈希、加入期限」，会话结束就删。转发的字节数只在内存和连接附件里，用来执行上限，会话结束就没有了。账号组存「`gid` → `groupKey`、成员的 `rid`、名片、到期时间」，成员离开就删，最后一个离开时整组删掉。IP 只存在打开的连接上，连接断了就没有了。`wrangler.jsonc` 关掉了 Workers 的日志（`observability.enabled: false`），也没有配 Logpush。Cloudflare 作为平台自己还能看到什么，以它的隐私政策为准。

## 12. 测试向量

`test/signal.test.ts` 的 `test vectors` 、`test/relay.test.ts` 的 `relay test vector` 和 `test/group.test.ts` 的 `group test vectors`（以及 `services/email-auth-worker/test` 里邮箱组秘密的那一组）用同一组数在 workerd 里重算，结果在 Node 的 `crypto` 下单独算过一遍。Go 和 Swift 客户端应当得到相同的值（十六进制，除非另说）：

```
seed        0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20
pub         79b5562e8fe654f94078b112e8a98ba7901f853ae695bed7e0e3910bad049664
rid         45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859
authKey     cfaa62b0983398fce8ef824df28a0dd02526bfe30bc586986b521230a8f24bc1
sealKey     95717c0db647c83fbe8c37526790d429585b025cba7c3ee5b83b9c622b6c233b
信令公钥    dd6ec33f159c6d6c550171d671a07921d702c2d231a710ce0c7a0fbbfdd46d1d

nonce       aa × 32
sid         55 × 16
register 的 sig
            297de340227e657bd9b72cd3f763d22575035bc1e18d0b3dba2a26e5cbff56e0
            1fe19f176131568e956bf94d3f7d33a605a1eb3014672a9c770d9c308abe0204
punch 的 proof
            145f8ef4c9932b02fa6bea81054ac3ae8f982efe3a7ea1d2ed19f7c0caff80a4
relay 的 proof（同一个 nonce）
            1a7f0a6cc20c26ba697feb31bccad9cb77781a8d0b7e0a845a3d3d49f28b89ce

账号组（第 8 节），S = 42 × 32：
gid           fa842a9b657ac16e3783caea0a799378591c87148329120da2611a6c4717fc52
groupKey      46a5c777599b58c57e5cf4baab05349384adc187a85cc6ac660668d9daece472
groupSealKey  4985842dc1b1ede5b9cc47fc77093155338ca2a92da553a1fe213db20ec8535e
list 的 proof（nonce = aa × 32）
              7d70750c866e862336fc3d04a1c3da3eda60175fc1a0ca74c51044439476cb6e

offer 的 sealed（iv = 0c × 12，明文是第 6 节的例子，ts = 1765324800），base64：
DAwMDAwMDAwMDAwMT/H3wYMVXIlFbL83SknhMMlZ2p+I0ERYS2wk0iedz3CCJeDgfm5XSkA3M22+INT0TnH6SIu0y9YluDaRUosr4C8/2NETjLgtX7/3TE50j46+PsBfaWTeNOGpnHILg1MlT/orz7SUA6OiDT4cxPLiVg==

名片（iv = 0c × 12，rid 就是上面的 rid，明文：
{"v":1,"deviceId":"3f2a9c1e5b7d40a8b6e1c2d3f4a5b6c7","name":"Studio Mac","pub":"ebVWLo/mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ=","ts":1765324800}），base64：
DAwMDAwMDAwMDAwModbl8oy+n0LjlBVKZ3+Habr8zgQiaBIL4lDFFQWLU0/fTjDrB05lFBr7MhE4lRzuv/JbyECpqMX+zurpMWu0V/UWGpJ8se+6YrrTtlsOSUIXwjsnTKrPBSiGw5tMnGcMpYLx1OyB07p8Moga7xYCkMpznQNu98juwhLVwPtReVlx4O0fs0i/kotNPC2vk4TF3ZGPVv9QHuS3RkYU9wk=

邮箱账号的组秘密（8.1.1）：
issuer        https://auth.precinct.cloud
email         alice@example.com
AccountKey    c94df9353fbd43fde56cef52e921bf56eecccf20996d8f7f8ce8a03db045c9ef
GROUP_KEY     k1:ERERERERERERERERERERERERERERERERERERERERERE=   （K = 11 × 32）
S             46c4f2cfdbcffc78d2a6602485ac4384265b1e6547adeae53c6c4e10ea476d0a
gid           56d1ec825990be96fa3a49208d84555955f93fc4fe0a97ce965c0ebfb428bbfa
groupKey      a2779c63d1f6c8a5906ecb784d4ca55f5c397ba4f990a0af12991657346315eb
groupSealKey  f1acde3d7c94a067c062d7836c1939bbcced59f79270f4d1a1cb5f3fd407ae4a
```

## 13. 开发和部署

```bash
cd services/signal
npm ci
npm test            # vitest，在本地的 workerd 里跑
npm run typecheck
npx wrangler dev    # 本地跑，ws://localhost:8787
```

`.github/workflows/signal.yml`：改到 `services/signal/` 的 PR 跑类型检查和测试；合并到 `main` 后自动 `wrangler deploy`。转发不需要新的绑定、密钥或存储迁移。账号组新增 Durable Object 类 `Group`（`wrangler.jsonc` 的迁移 `v2`），`wrangler deploy` 自动建好，不需要在控制台操作，也不需要新的密钥。

第一次部署前要做的（都在 Cloudflare 控制台，或由仓库管理员做）：

1. **GitHub secrets**：复用 `site.yml` 的 `CLOUDFLARE_API_TOKEN` 和 `CLOUDFLARE_ACCOUNT_ID`，不用新建。这个令牌来自「Edit Cloudflare Workers」模板、限定在这个账号和 `precinct.cloud`，已经够用：能部署 Worker、建 Durable Object、配自定义域名。
2. **DNS**：不用手动加记录。`routes` 里的 `custom_domain: true` 会在第一次部署时自动给 `signal.precinct.cloud` 建 DNS 记录和证书。前提是 `precinct.cloud` 里**还没有** `signal` 这个名字的记录，有的话先删掉。
3. **套餐**：SQLite 存储的 Durable Object 在免费套餐上可用，但免费套餐每天有请求数和 Durable Object 时长的上限；Rate Limiting 绑定对套餐的要求以 Cloudflare 当时的文档为准。部署前在控制台确认当前套餐支持这两样、配额够用。用户多起来以后（几千台电脑常驻）换 Workers Paid 更稳妥。
4. 部署后检查：`curl -i https://signal.precinct.cloud/v1/phone?rid=$(printf '0%.0s' {1..64})` 应当返回 `426`。

## 14. 还没做的

- 账号组的 Go 和 Swift 客户端（第 8 节）。
- 邮箱账号组秘密的客户端部分：登录时保存 `groupSecrets`、每天刷新、轮换期间列两个组（8.1.1、8.1.2）。
- 按设备对、每天轮换的 `rid`（第 2 节末尾）。
- 电脑在 `answer` 里拒绝的显式消息：现在不想接受就不回，手机等 15 秒超时。
