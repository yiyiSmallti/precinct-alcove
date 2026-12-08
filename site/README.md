# Alcove 官网

Alcove 的官网：首页、下载页、插件页。Astro 静态站，由 `.github/workflows/site.yml` 构建后发布到 Cloudflare Pages（项目名 `alcove`）。视觉按 Precinct 设计系统（`precinct-charter` 的 `docs/design-system/index.html`）。

## 数据从哪来

页面里的版本、安装包和插件不手写，构建时读取：

| 内容 | 来源 | 代码 |
| --- | --- | --- |
| 最新版本、发布日期、更新说明 | 本仓库 Releases 的 `update-darwin-arm64.json` | `src/lib/release.ts` |
| 安装包文件名与 SHA-256 | 同一版本的 `SHA256SUMS` | `src/lib/release.ts` |
| 安装包大小 | 对下载地址发 HEAD 请求 | `src/lib/release.ts` |
| 插件列表 | 插件市场正式签名索引 `plugins/index.json`（与 `internal/app/market.go` 同一地址） | `src/lib/market.ts` |

都走 Releases 的下载地址，不调用 GitHub API。任何一项读不到或对不上，构建直接失败，线上继续是上一次成功发布的版本。安装包改名时，要同步改 `src/lib/release.ts` 里的文件名规则。

插件的中文名、标识和分组在 `src/lib/market.ts` 的 `DISPLAY` 里。索引里新出现、这里没写的插件会显示在「其它」组。

## 什么时候重建

见 `.github/workflows/site.yml`：`site/` 合进 main、`release` 流水线发布成功之后、每天一次（带上插件市场的更新），也可以在 Actions 页手动运行。改 `site/` 的 PR 只构建不发布；只有 main 会发布。

## 本地运行

需要 Node 22.23 或更新（`.node-version` 写的是 24）。

```sh
cd site
npm install
npm run dev      # http://localhost:4321
npm run build    # 产物在 dist/
```

## Cloudflare 一次性设置

1. 建 Pages 项目（只需一次，用自己的 Cloudflare 账号登录）：

   ```sh
   cd site
   npx wrangler login
   npx wrangler pages project create alcove --production-branch main
   ```

2. 在 Cloudflare 控制台 › 账户 › API 令牌，用「自定义令牌」建一个只有 *Account › Cloudflare Pages › Edit* 权限的令牌。
3. 在本仓库 Settings › Secrets and variables › Actions 里加两个机密：`CLOUDFLARE_API_TOKEN`（上一步的令牌）和 `CLOUDFLARE_ACCOUNT_ID`（控制台右侧栏的账户 ID）。
4. 在 Actions 页手动运行一次 site 流水线，站点会出现在 `alcove.pages.dev`（名字被占用时 Cloudflare 会加后缀，以项目页显示的为准）。

## 自有域名

在 Pages 项目的「自定义域」里添加，例如 `alcove.precinct.cn`。域名的 DNS 托管在 Cloudflare 时，记录和证书会自动配好；不在 Cloudflare 时，按页面提示加一条 CNAME 指向项目的 `*.pages.dev` 地址。`*.pages.dev` 在国内有时解析不稳定，对外宣传用自有域名。
