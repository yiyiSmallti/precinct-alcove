import { defineConfig } from 'astro/config';

// 纯静态站，产物在 dist/，由 .github/workflows/site.yml 发布到 GitHub Pages。
// SITE_URL、SITE_BASE 由 actions/configure-pages 给出：没绑自有域名时 base 是 /precinct-alcove，
// 绑了域名后是空。本地开发不设，站点在根路径。
export default defineConfig({
  output: 'static',
  trailingSlash: 'ignore',
  site: process.env.SITE_URL || undefined,
  base: process.env.SITE_BASE || '/',
});
