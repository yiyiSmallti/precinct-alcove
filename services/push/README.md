# AlcoveGO 后台推送

前台提醒和最近通知直接使用已配对设备间的连接，不需要这个服务。后台推送默认关闭。只有受管理的电脑需要配置转发服务，不要把共用的服务凭据打包进公共客户端。

## 配置

1. 在 Apple 开发者账户中为 `com.precinct.alcove.mobile` 开启 Push Notifications，并准备对应环境的 APNs 签名密钥。
2. 在本目录用 Wrangler 为独立 Worker 设置四个 secret。分别运行 `npx wrangler secret put APNS_KEY`（完整的 .p8 PEM）、`npx wrangler secret put KEY_ID`、`npx wrangler secret put TEAM_ID`、`npx wrangler secret put PUSH_SECRET`（独立生成的高熵服务凭据）。用 `npx wrangler deploy` 部署生产服务。开发环境单独部署，设置 `SANDBOX=true`，不要混用两种环境的设备标识。
3. 可以在 Alcove 数据目录中创建仅当前用户可读写的 `push-provider.json`，格式为 `{"url":"https://你的服务域名/push","secret":"服务凭据"}`。macOS 和 Linux 下文件权限应为 0600。也可在电脑端宿主进程设置 `ALCOVE_PUSH_URL=https://你的服务域名/push` 和 `ALCOVE_PUSH_SECRET`（与该服务的 PUSH_SECRET 相同），再启动宿主。只在信任宿主及其子进程的环境中配置。Apple 签名密钥仅保留在 Worker。
4. 在仓库设置变量 `ALCOVE_APNS_ENABLED=true`，TestFlight 归档会请求生产推送权限。开发真机构建使用 `ALCOVE_APP_ENTITLEMENTS=Push.entitlements ALCOVE_APNS_ENVIRONMENT=development`。核对导出的签名包含对应的 aps-environment。
5. 手机连接有完整权限的电脑，在「待办 → 通知」打开「这台电脑的后台推送」，同意系统授权。锁屏后从电脑向 Index 发送任务，核对接单和结束提醒。关闭开关后再次验证不再收到后台通知。

## 设备与数据

每台电脑分别订阅。服务接收 APNs 设备标识、固定通知文案、一个随机的提醒编号，以及说明提醒与什么有关的 `data`。`data` 只有不透明的编号：

| 键 | 内容 |
| --- | --- |
| `d` | 这台电脑的设备编号 |
| `w` | 工作区编号 |
| `s` | 会话编号 |
| `k` | 类型：`approval`、`question`、`done`、`failed`、`progress`、`other` |
| `r` | 审批或提问的编号 |
| `b` | 助手编号 |
| `n` | 这台电脑上待处理的审批和提问数 |

空的键不发送。这里不能放名称、标题、对话、命令和路径，手机收到后按编号在本机查名称。提醒原文带有任务标题或助手名称时，电脑只把对应的固定文案发给服务。服务逐个检查这些值，只留下认识的键和格式正确的编号，其余丢掉，提醒照常送达。没有 `data` 的请求（旧版电脑）得到和以前一样的通知；旧版服务会忽略 `data`。要让手机收到这些编号，需要重新部署服务。

主机保留最近 50 条提醒，重启清空。订阅保存在主机数据目录的 `push-targets.json`（仅当前用户可读写），电脑重启后继续有效。有效期三十天，手机重连时自动续订。

关闭推送时需要连接该电脑。只在手机上忘记电脑无法撤回已登记的订阅，应先关闭推送或从电脑撤销配对。撤销配对、只读权限或收到 Apple 410 后，主机停止向该订阅发送并删除它。

网络错误、429 和 5xx 会在 2 秒、10 秒、30 秒后重试，仍失败就放弃。重试带同一个提醒编号，Apple 用它替换重复的通知。最多 8 个请求同时发送，其余排队（最多 256 条，满了先丢最早的），等了超过 10 分钟的不再发送。文案按 UTF-16 计最多 100 个单位，超出由电脑截断。没有送达的提醒可在应用内的最近通知里查看。

在本目录运行 `node --test worker.test.mjs` 可用临时密钥和模拟 Apple 响应测试，无需真实推送凭据。
