import { defineConfig } from 'astro/config';

// 纯静态站，产物在 dist/，由 .github/workflows/site.yml 用 wrangler.jsonc 发布到 Cloudflare（根路径）。
export default defineConfig({
  output: 'static',
  trailingSlash: 'ignore',
});
