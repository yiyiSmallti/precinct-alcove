# AlcoveGO 后台推送

前台提醒和最近通知直接使用已配对设备间的连接，不需要这个服务。后台推送默认关闭。只有受管理的电脑需要配置转发服务，不要把共用的服务凭据打包进公共客户端。

## 配置

1. 在 Apple 开发者账户中为 `com.precinct.alcove.mobile` 开启 Push Notifications，并准备对应环境的 APNs 签名密钥。
2. 在本目录用 Wrangler 为独立 Worker 设置四个 secret。分别运行 `npx wrangler secret put APNS_KEY`（完整的 .p8 PEM）、`npx wrangler secret put KEY_ID`、`npx wrangler secret put TEAM_ID`、`npx wrangler secret put PUSH_SECRET`（独立生成的高熵服务凭据）。用 `npx wrangler deploy` 部署生产服务。开发环境单独部署，设置 `SANDBOX=true`，不要混用两种环境的设备标识。
3. 可以在 Alcove 数据目录中创建仅当前用户可读写的 `push-provider.json`，格式为 `{"url":"https://你的服务域名/push","secret":"服务凭据"}`。macOS 和 Linux 下文件权限应为 0600。也可在电脑端宿主进程设置 `ALCOVE_PUSH_URL=https://你的服务域名/push` 和 `ALCOVE_PUSH_SECRET`（与该服务的 PUSH_SECRET 相同），再启动宿主。只在信任宿主及其子进程的环境中配置。Apple 签名密钥仅保留在 Worker。
4. 在仓库设置变量 `ALCOVE_APNS_ENABLED=true`，TestFlight 归档会请求生产推送权限。开发真机构建使用 `CODE_SIGN_ENTITLEMENTS=Push.entitlements ALCOVE_APNS_ENVIRONMENT=development`。核对导出的签名包含对应的 aps-environment。
5. 在手机的「我 → 设置 → 通知」打开「后台推送」，同意系统授权。锁屏后从电脑向 Index 发送任务，核对接单和结束提醒。关闭开关后再次验证不再收到后台通知。

## 设备与数据

手机用一个开关为所有已配对且支持推送的电脑登记。服务只接收 APNs 设备标识和固定通知文案，不接收对话、任务标题和工具参数。主机保留最近 50 条提醒，重启清空。订阅保存在主机内存中，有效期七天，手机重连时自动续订。电脑重启后需要手机重新连接一次。

关闭后手机向系统取消登记，并向已配对电脑撤回订阅。暂时连不上的电脑会在手机回到前台或重连时重试。忘记电脑时手机会尝试撤回；如果电脑离线，在电脑端撤销配对可立即停止该电脑的推送。撤销配对、只读权限或收到 Apple 410 后，主机停止向该订阅发送。网络错误和并发超限时不重试，可在应用内查看最近通知。

在本目录运行 `node --test worker.test.mjs` 可用临时密钥和模拟 Apple 响应测试，无需真实推送凭据。
