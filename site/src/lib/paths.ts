// 站内地址都经过这里：GitHub Pages 没绑自有域名时，站点在 /precinct-alcove/ 子路径下，
// 构建时由 SITE_BASE 传入（见 astro.config.mjs）；绑了域名后 base 是 /，地址不变。
const base = import.meta.env.BASE_URL.replace(/\/$/, '');

export function path(p: `/${string}`): string {
  return `${base}${p}`;
}
