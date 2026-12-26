# Alcove 官网

Alcove 的官网 <https://alcove.precinct.cloud>：首页、下载页、插件页。Astro 静态站，由 `.github/workflows/site.yml` 构建后按 `wrangler.jsonc` 发布到 Cloudflare（只托管静态文件的 Worker `alcove`，没有服务端代码）。视觉按 Precinct 设计系统（`precinct-charter` 的 `docs/design-system/index.html`）。

## 数据从哪来

页面里的版本、安装包和插件不手写，构建时读取：

| 内容 | 来源 | 代码 |
| --- | --- | --- |
| 最新版本、发布日期、更新说明 | 本仓库 Releases 的 `update-darwin-arm64.json` | `src/lib/release.ts` |
| 电脑安装包与 SHA-256 | 清单中版本对应的 `v<版本>/SHA256SUMS`，用 HEAD 查询文件大小 | `src/lib/release.ts` |
| Android 正式版 | 同版 `alcovego-android-v<版本>/SHA256SUMS` 中的 `AlcoveGO-<版本>-official.apk`，构建时下载核对 SHA-256 并计算大小 | `src/lib/release.ts` |
| 插件列表 | 插件市场正式签名索引 `plugins/index.json`（与 `internal/app/market.go` 同一地址） | `src/lib/market.ts` |

构建只用一次 latest 确定版本，再按具体标签读取下载地址和版本说明，不调用 GitHub API。无需手动修改版本号、文件大小或摘要。Android 正式包缺失或校验失败时，构建会中止，线上继续使用上一次成功部署的页面，不会切换到签名不同的预览包。安装包改名时，要同步改 `src/lib/release.ts` 里的文件名规则。

插件的中文名、标识和分组在 `src/lib/market.ts` 的 `DISPLAY` 里。索引里新出现、这里没写的插件会显示在「其它」组。

## 什么时候重建

见 `.github/workflows/site.yml`：`site/` 合进 main、`android-production` 确认同版正式包发布后发送 `android-published` 事件、每天一次（带上插件市场的更新），也可以在 Actions 页手动运行。改 `site/` 的 PR 只构建不发布；只有 main 会发布。

## 本地运行

需要 Node 22.23 或更新（`.node-version` 写的是 24）。

```sh
cd site
npm install
npm test         # 版本一致性、正式渠道、缺包和摘要校验
npm run dev      # http://localhost:4321
npm run build    # 产物在 dist/
```

## Cloudflare 设置

域名 `precinct.cloud` 的 DNS 在 Cloudflare。`wrangler.jsonc` 里的 `routes` 把 `alcove.precinct.cloud` 设为 Worker 的自定义域，每次发布时同步，DNS 记录和证书由 Cloudflare 自动管理；不开 `*.workers.dev` 地址（国内常连不上）。根域 `precinct.cloud` 在控制台 › 规则 › 重定向规则里 301 到 `alcove.precinct.cloud`，保留路径和查询串。

流水线发布要两个机密，在本仓库 Settings › Secrets and variables › Actions 里加：

- `CLOUDFLARE_API_TOKEN`：控制台 › 我的个人资料 › API 令牌 › 创建令牌，选「编辑 Cloudflare Workers」模板，账户资源只选这个账户，区域资源只选 `precinct.cloud`。
- `CLOUDFLARE_ACCOUNT_ID`：控制台首页右侧栏或地址栏里的 32 位账户 ID。

本机手动发布（用自己的 Cloudflare 账号登录一次）：

```sh
cd site
npx wrangler login
npm run build && npx wrangler deploy
```
