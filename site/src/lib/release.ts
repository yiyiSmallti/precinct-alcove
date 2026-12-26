// 构建时读取 Alcove 的最新发布。
// 用 Releases 里的更新清单和 SHA256SUMS，不走 GitHub API，避开匿名调用的限额。
// 任何一项读不到或对不上就让构建失败：Cloudflare Pages 会继续提供上一次成功的版本。

const REPO = 'yiyiSmallti/precinct-alcove';
const LATEST = `https://github.com/${REPO}/releases/latest/download`;

export const REPO_URL = `https://github.com/${REPO}`;
export const RELEASES_URL = `${REPO_URL}/releases`;
// Android has its own tag. Keep the desktop updater on releases/latest.
const androidVersion = '0.1.291';
const androidTag = `alcovego-android-v${androidVersion}`;
const androidFile = `AlcoveGO-${androidVersion}-official.apk`;
export const android = {
  version: androidVersion,
  file: androidFile,
  size: 19265362,
  sha256: 'fe9b3487974351f62a93dfaf83e5a8744a183d17c7fd848857c6c05d1c8ba317',
  certificate: '67056a5aa0295b93340e3f65ea92622c052647cfaaf5694d6aaacebee950786f',
  url: `${RELEASES_URL}/download/${androidTag}/${androidFile}`,
  notes: `${RELEASES_URL}/tag/${androidTag}`,
};

export const INSTALL_MAC = `curl -fsSL ${LATEST}/install.sh | sh`;
export const INSTALL_WIN = `irm ${LATEST}/install.ps1 | iex`;

export type Platform = 'mac-arm64' | 'mac-x64' | 'win-x64';

export interface Download {
  platform: Platform;
  os: 'mac' | 'win';
  label: string;
  detail: string;
  file: string;
  url: string;
  size: number;
  sha256: string;
}

export interface Release {
  version: string;
  publishedAt: Date;
  notes: string[];
  pageUrl: string;
  checksumsUrl: string;
  downloads: Download[];
}

interface Manifest {
  version: string;
  notes?: string;
  date: string;
}

async function get(url: string, init?: RequestInit): Promise<Response> {
  const res = await fetch(url, { redirect: 'follow', ...init });
  if (!res.ok) throw new Error(`请求 ${url} 失败：HTTP ${res.status}`);
  return res;
}

async function sizeOf(url: string): Promise<number> {
  const res = await get(url, { method: 'HEAD' });
  const size = Number(res.headers.get('content-length'));
  if (!Number.isFinite(size) || size <= 0) throw new Error(`${url} 没有返回文件大小`);
  return size;
}

async function load(): Promise<Release> {
  const manifest = (await (await get(`${LATEST}/update-darwin-arm64.json`)).json()) as Manifest;
  const v = manifest.version;
  if (!/^\d+\.\d+\.\d+$/.test(v)) throw new Error(`更新清单里的版本号不是正式版：${v}`);

  const sums = new Map<string, string>();
  for (const line of (await (await get(`${LATEST}/SHA256SUMS`)).text()).split('\n')) {
    const m = line.trim().match(/^([0-9a-f]{64})\s+\*?(.+)$/);
    if (m) sums.set(m[2], m[1]);
  }

  const wanted: Array<Omit<Download, 'url' | 'size' | 'sha256'>> = [
    { platform: 'mac-arm64', os: 'mac', label: 'macOS', detail: 'Apple 芯片', file: `alcove-${v}-arm64.dmg` },
    { platform: 'mac-x64', os: 'mac', label: 'macOS', detail: 'Intel', file: `alcove-${v}-amd64.dmg` },
    { platform: 'win-x64', os: 'win', label: 'Windows', detail: 'x64', file: `alcove-setup-${v}-amd64.exe` },
  ];

  const downloads = await Promise.all(
    wanted.map(async (d) => {
      const sha256 = sums.get(d.file);
      if (!sha256) throw new Error(`v${v} 的 SHA256SUMS 里没有 ${d.file}，安装包命名可能变了，需要同步改 src/lib/release.ts`);
      const url = `${RELEASES_URL}/download/v${v}/${d.file}`;
      return { ...d, url, sha256, size: await sizeOf(url) };
    }),
  );

  const notes = (manifest.notes ?? '')
    .split('\n')
    .map((l) => l.replace(/^\s*-\s+/, '').trim())
    .filter((l) => l.length > 0);

  return {
    version: v,
    publishedAt: new Date(manifest.date),
    notes,
    pageUrl: `${RELEASES_URL}/tag/v${v}`,
    checksumsUrl: `${RELEASES_URL}/download/v${v}/SHA256SUMS`,
    downloads,
  };
}

let cached: Promise<Release> | undefined;

/** 整个构建只读一次。 */
export function latestRelease(): Promise<Release> {
  cached ??= load();
  return cached;
}

const dateFmt = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai',
  year: 'numeric',
  month: 'numeric',
  day: 'numeric',
});

/** 「2026 年 12 月 8 日」：按北京时间，数字与汉字之间留空格，和设计系统的文案一致。 */
export function formatDate(d: Date): string {
  const parts = Object.fromEntries(dateFmt.formatToParts(d).map((p) => [p.type, p.value]));
  return `${parts.year} 年 ${parts.month} 月 ${parts.day} 日`;
}

export function formatSize(bytes: number): string {
  return `${Math.round(bytes / 1024 / 1024)} MB`;
}
