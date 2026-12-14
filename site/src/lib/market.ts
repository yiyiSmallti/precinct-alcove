// 构建时读取 Alcove 插件市场的正式签名索引（与 precinct-alcove internal/app/market.go 的
// officialMarketIndexJSON 是同一个地址）。读不到就让构建失败。

export const MARKET_INDEX_URL = 'https://market.precinct.cloud/plugins/index.json';

export type GroupKey = 'daily' | 'tools' | 'work' | 'other';

export const GROUPS: Array<{ key: GroupKey; title: string; lead?: string }> = [
  { key: 'daily', title: '日常与组织' },
  {
    key: 'tools',
    title: '办公工具',
    lead: '装上后到插件设置里点「安装 CLI」，按提示在终端授权。之后 Index 和其它运行时都能用这些官方命令行。',
  },
  { key: 'work', title: '文档与工作方法' },
  { key: 'other', title: '其它' },
];

interface Display {
  title: string;
  mark: string;
  group: GroupKey;
  /** 索引里的说明是英文时，用这里的中文说明。 */
  summary?: string;
}

// 只管怎么显示：名字、标识、分组。插件有没有、版本多少，全部以索引为准。
const DISPLAY: Record<string, Display> = {
  '@precinct/daily': {
    title: 'daily',
    mark: 'm-index',
    group: 'daily',
    summary: '让 Index 成为你的日常助手：对话、记忆、日程提醒和信箱。装上它就是个人版。',
  },
  '@precinct/cloister': {
    title: 'cloister',
    mark: 'm-cloister',
    group: 'daily',
    summary: '加入所在机构的组织：组织工作区、同步与租约、云端任务。需要机构部署 Cloister。',
  },
  '@precinct/github-cli': { title: 'GitHub', mark: 'm-cli', group: 'tools' },
  '@precinct/gitlab-cli': { title: 'GitLab', mark: 'm-cli', group: 'tools' },
  '@precinct/feishu-cli': { title: '飞书', mark: 'm-cli', group: 'tools' },
  '@precinct/wecom-cli': { title: '企业微信', mark: 'm-cli', group: 'tools' },
  '@precinct/dingtalk-cli': { title: '钉钉', mark: 'm-cli', group: 'tools' },
  '@precinct/tmeet-cli': { title: '腾讯会议', mark: 'm-cli', group: 'tools' },
  '@precinct/quire': { title: 'Quire', mark: 'm-quire', group: 'work' },
  '@precinct/muniment': { title: 'Muniment', mark: 'm-muniment', group: 'work' },
  '@precinct/pstack': { title: 'pstack', mark: 'm-pstack', group: 'work' },
  '@precinct/browser': { title: '浏览器控制', mark: 'm-browser', group: 'other' },
  '@precinct/computer-use': { title: '电脑操作 · Computer Use', mark: 'm-computer-use', group: 'other' },
};

export interface Plugin {
  name: string;
  title: string;
  summary: string;
  version: string;
  prerelease: boolean;
  /** 「Alcove 0.1.7 起」，索引没写下限时为空。 */
  requires?: string;
  publishedAt: Date;
  mark: string;
  group: GroupKey;
}

export interface Market {
  signedAt: Date;
  plugins: Plugin[];
}

interface RawVersion {
  version: string;
  description?: string;
  publishedAt: string;
  alcove?: { host?: string };
}

interface RawIndex {
  schemaVersion: number;
  signedAt: string;
  plugins: Array<{ name: string; versions: RawVersion[] }>;
}

function minHost(range?: string): string | undefined {
  const m = range?.match(/>=\s*(\d+\.\d+\.\d+)/);
  return m ? `Alcove ${m[1]} 起` : undefined;
}

async function load(): Promise<Market> {
  const res = await fetch(MARKET_INDEX_URL);
  if (!res.ok) throw new Error(`读取插件索引失败：HTTP ${res.status}（${MARKET_INDEX_URL}）`);
  const index = (await res.json()) as RawIndex;
  if (!Array.isArray(index.plugins)) throw new Error('插件索引里没有 plugins 数组，索引格式可能变了');

  const order = GROUPS.map((g) => g.key);
  // 组内按 DISPLAY 里写的顺序排（daily 在 cloister 前），索引里新出现的排在最后。
  const known = Object.keys(DISPLAY);
  const rank = (name: string) => (known.includes(name) ? known.indexOf(name) : known.length);
  const plugins = index.plugins
    .filter((p) => p.versions.length > 0)
    .map((p): Plugin => {
      const latest = [...p.versions].sort((a, b) => Date.parse(b.publishedAt) - Date.parse(a.publishedAt))[0];
      const shown = DISPLAY[p.name] ?? { title: p.name.replace(/^@[^/]+\//, ''), mark: 'm-dovetail', group: 'other' };
      return {
        name: p.name,
        title: shown.title,
        summary: shown.summary ?? latest.description ?? '',
        version: latest.version,
        prerelease: latest.version.includes('-'),
        requires: minHost(latest.alcove?.host),
        publishedAt: new Date(latest.publishedAt),
        mark: shown.mark,
        group: shown.group,
      };
    })
    .sort(
      (a, b) =>
        order.indexOf(a.group) - order.indexOf(b.group) || rank(a.name) - rank(b.name) || a.name.localeCompare(b.name),
    );

  return { signedAt: new Date(index.signedAt), plugins };
}

let cached: Promise<Market> | undefined;

export function market(): Promise<Market> {
  cached ??= load();
  return cached;
}
