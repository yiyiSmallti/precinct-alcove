# Alcove 打洞协调服务：协议 `alcove-signal/1`

状态：服务端已实现（本目录），客户端（Go 的 `internal/mesh`、Swift 的 `mobile/AlcoveKit`）还没有做。设计背景见 `docs/mesh-nat-traversal.md` 第 8 节。

## 1. 它做什么，不做什么

- **做**：手机想连家里的电脑时，帮两边交换一次地址：各自的候选地址列表（加密的）和服务看到的公网 IP。交换完手机就断开，两边自己打洞，直接用 UDP / QUIC 连，之后照常跑 `alcove-e2ee/1` 握手。
- **不做**：不转发任何连接数据，不做 STUN（见第 7 节），不保存日志。一次手机连接里服务只转两条消息：手机的 `punch` 变成发给电脑的 `offer`，电脑的 `answer` 原样回给手机，每条不超过 1 KiB 的密文。
- **默认关闭**：电脑只在用户打开「通过 Alcove 协调服务寻找直连路径」后才连它；手机只在要连这样一台电脑时才连它。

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
   {"t":"register","sigKey":"<信令公钥，32 字节>","authKey":"<32 字节>","sig":"<64 字节>"}
   ```

   `sig = Ed25519Sign(信令私钥, L("register") ‖ nonce ‖ rid（64 字节 ASCII）‖ authKey)`。
3. 服务回 `{"t":"registered","ttl":86400}`。`ttl` 秒后服务以 `expired` 关闭连接，电脑重连即可。
4. 保活：每 50 秒左右发文本帧 `ping`（不是 JSON），服务回 `pong`。这由运行时直接应答，不唤醒 Durable Object，空闲的电脑几乎不花钱。150 秒没有 `ping` 的电脑被当成掉线（下一个手机来时关掉它，错误码 `stale`）。
5. 收到 `{"t":"offer","sid":"<16 字节>","sealed":"<…>","ip":"<手机的公网 IP>"}` 时：
   - 先按第 6 节打开 `sealed`。**打不开、`ts` 不新鲜（与本机时间相差超过 120 秒）或 `sid` 最近用过，就什么也不做**，不能向里面的任何地址发包（`docs/mesh-nat-traversal.md` 的 INV-R5）。
   - 准备自己的候选地址，回 `{"t":"answer","sid":"<同一个 sid>","sealed":"<…>"}`，然后开始向手机的候选地址发探测包（次数和时长有上限，见文档 6.3 节）。
   - 不想接受（比如设备已被吊销）就不回；手机 15 秒后超时。
6. 断线重连：指数退避加随机抖动（0.5 秒起，最长 60 秒，每次乘 0.5–1.5 的随机数）。服务重新部署时所有电脑同时掉线，没有抖动会挤在同一秒重连。

**登记绑定（先到先得）**：一个 `rid` 第一次登记时，服务记下它的信令公钥。之后只有同一个信令公钥能在这个 `rid` 上登记，别的密钥得到 `conflict`。最后一次登记满 30 天后绑定作废，由别的密钥登记也行。抢注要先知道 `rid`，而 `rid` 只有知道 `pub` 的人能算。就算有人抢注了，手机打洞后跑的 `alcove-e2ee/1` 握手也会失败：抢注者能做的只是让这台电脑连不上（拒绝服务），读不到也改不了任何东西。

**同一 `rid` 只留一条**：新的登记成功后，旧的连接以 `replaced` 关闭。所以一台电脑不要同时开两条。

## 5. 手机端

1. 要连的电脑打开了协调服务（手机怎么知道，由控制面告诉它，是客户端的事），并且局域网、已知地址都连不上时，连 `/v1/phone?rid=<rid>`。
2. 收到 `hello` 后发：

   ```json
   {"t":"punch","sid":"<16 字节随机>","proof":"<32 字节>","sealed":"<…>"}
   ```

   `proof = HMAC-SHA256(authKey, L("punch") ‖ nonce ‖ sid)`。
3. 成功时收到 `{"t":"answer","sid":"…","sealed":"…","ip":"<电脑的公网 IP>"}`，服务随即以 1000 关闭连接。手机打开 `sealed`（第 6 节），开始打洞。
4. 失败时收到 `{"t":"error","code":"unavailable"}`。电脑没登记、不在线、`proof` 不对、电脑在等待中掉线，**都是这一个错误码**，陌生人分不出「这台电脑存在但不在线」和「不存在」。
5. 整条连接最长 15 秒，超时得到 `timeout`。

手机不保持长连接，用完就断，不在后台连。

## 6. `sealed`：加密的候选地址

服务不解析它，只检查是 base64、解码后 1 到 1024 字节。格式由两端约定，如下：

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

## 7. STUN

服务不做 STUN。客户端直接用 Cloudflare 的公共 STUN：`stun.cloudflare.com:3478`（UDP，RFC 5389 Binding）。这个服务本来就跑在 Cloudflare 上，Cloudflare 已经看得到连进来的 IP，用它的 STUN 不会多出一个第三方。

- 电脑：打洞前从打洞用的那个 UDP 套接字发一个 Binding 请求，拿到外部 IPv4 地址和端口，放进 `addrs`。
- 手机：4G/5G 上 IPv4 多是对称 NAT，STUN 测出的端口对打洞没用；手机只在 Wi-Fi 上做 STUN。IPv6 不需要 STUN（文档 9.4 节）。
- 想判断 NAT 类型，可以从同一个本地端口分别问 `stun.cloudflare.com` 的两个解析结果，比较外部端口。

## 8. 错误码和限制

服务出错时先发 `{"t":"error","code":"…"}` 再关闭连接。

| `code` | 关闭码 | 意思 |
|---|---|---|
| `bad_request` | 1008 | 格式不对、字段长度不对、二进制帧、当前状态下不允许的消息（手机发第二条、未登记的电脑发 `answer` 等） |
| `too_large` | 1009 | 帧超过 2048 字节 |
| `rate_limited` | 1008 | 这个 `rid` 上的 `punch` 或 `register` 太频繁 |
| `bad_signature` | 1008 | `register` 的签名不对 |
| `conflict` | 1008 | 这个 `rid` 绑定了别的信令公钥 |
| `unavailable` | 1008 或 1000 | 见第 5 节 |
| `timeout` | 1000 | 电脑 10 秒内没登记，或手机 15 秒内没完成 |
| `expired` | 1000 | 电脑的会话满 24 小时 |
| `replaced` | 1000 | 同一 `rid` 有了新的登记 |
| `stale` | 1000 | 电脑 150 秒没有 `ping` |

升级请求阶段的 HTTP 错误：`400`（`rid` 格式不对）、`404`（路径不对）、`426`（不是 WebSocket）、`429`（来源地址连接太频繁，或这台电脑同时有 4 个手机在等）。

| 限制 | 值 | 在哪 |
|---|---|---|
| 新连接，每来源地址（IPv6 按 /64）每角色 | 60 次 / 分钟（按 Cloudflare 机房分别计） | Worker，Rate Limiting 绑定 |
| `punch`，每 `rid` | 12 次 / 分钟（含证明错误的） | Durable Object，内存 |
| `register`，每 `rid` | 6 次 / 分钟 | 同上 |
| 同时等待的手机，每 `rid` | 4 | 同上 |
| 帧大小 | 2048 字节 | 同上 |
| `sealed` | 解码后 1024 字节 | 同上 |
| 电脑登记期限 / 会话长度 / 掉线判断 | 10 秒 / 24 小时 / 150 秒 | 同上 |
| 绑定保留 | 最后一次登记后 30 天 | Durable Object 存储 |

每 `rid` 的计数只在内存里。对象只有空闲一阵后才会被移出内存，所以有人持续刷的时候计数一直在；移出后计数清零，无害。

## 9. 服务能看到什么

- 电脑在线时的公网 IP（IPv4 或 IPv6，取决于它用哪个连过来）、上线和掉线时间、`rid`、信令公钥、`authKey`。
- 手机连过来时的公网 IP，它要连哪个 `rid`，什么时候，成没成功（有没有 `answer`）。
- **看不到**：设备 id、设备名、账号、Ed25519 身份公钥、`sealed` 里的候选地址（含局域网地址）、之后两端之间传的任何东西。
- 服务只在 Durable Object 存储里存「`rid` → 信令公钥、`authKey`、最后登记时间」，30 天后删除。IP 只存在打开的连接上，连接断了就没有了。`wrangler.jsonc` 关掉了 Workers 的日志（`observability.enabled: false`），也没有配 Logpush。Cloudflare 作为平台自己还能看到什么，以它的隐私政策为准。

## 10. 测试向量

`test/signal.test.ts` 的 `test vectors` 用同一组数在 workerd 里重算，结果在 Node 的 `crypto` 下单独算过一遍。Go 和 Swift 客户端应当得到相同的值（十六进制，除非另说）：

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

offer 的 sealed（iv = 0c × 12，明文是第 6 节的例子，ts = 1765324800），base64：
DAwMDAwMDAwMDAwMT/H3wYMVXIlFbL83SknhMMlZ2p+I0ERYS2wk0iedz3CCJeDgfm5XSkA3M22+INT0TnH6SIu0y9YluDaRUosr4C8/2NETjLgtX7/3TE50j46+PsBfaWTeNOGpnHILg1MlT/orz7SUA6OiDT4cxPLiVg==
```

## 11. 开发和部署

```bash
cd services/signal
npm ci
npm test            # vitest，在本地的 workerd 里跑
npm run typecheck
npx wrangler dev    # 本地跑，ws://localhost:8787
```

`.github/workflows/signal.yml`：改到 `services/signal/` 的 PR 跑类型检查和测试；合并到 `main` 后自动 `wrangler deploy`。

第一次部署前要做的（都在 Cloudflare 控制台，或由仓库管理员做）：

1. **GitHub secrets**：复用 `site.yml` 的 `CLOUDFLARE_API_TOKEN` 和 `CLOUDFLARE_ACCOUNT_ID`，不用新建。这个令牌来自「Edit Cloudflare Workers」模板、限定在这个账号和 `precinct.cloud`，已经够用：能部署 Worker、建 Durable Object、配自定义域名。
2. **DNS**：不用手动加记录。`routes` 里的 `custom_domain: true` 会在第一次部署时自动给 `signal.precinct.cloud` 建 DNS 记录和证书。前提是 `precinct.cloud` 里**还没有** `signal` 这个名字的记录，有的话先删掉。
3. **套餐**：SQLite 存储的 Durable Object 在免费套餐上可用，但免费套餐每天有请求数和 Durable Object 时长的上限；Rate Limiting 绑定对套餐的要求以 Cloudflare 当时的文档为准。部署前在控制台确认当前套餐支持这两样、配额够用。用户多起来以后（几千台电脑常驻）换 Workers Paid 更稳妥。
4. 部署后检查：`curl -i https://signal.precinct.cloud/v1/phone?rid=$(printf '0%.0s' {1..64})` 应当返回 `426`。

## 12. 还没做的

- Go 和 Swift 客户端（下一个 PR，等 `internal/mesh` 的敲门和 IPv6 改动合并后）。
- 按设备对、每天轮换的 `rid`（第 2 节末尾）。
- 电脑在 `answer` 里拒绝的显式消息：现在不想接受就不回，手机等 15 秒超时。
