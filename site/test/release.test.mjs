import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';

const pkg = 'signed APK';
const digest = createHash('sha256').update(pkg).digest('hex');
let instance = 0;

async function fakeRelease(t, version, { apk = pkg, checksum, missing } = {}) {
  const { latestRelease, RELEASES_URL: root } = await import(`../src/lib/release.ts?test=${++instance}`);
  const desktop = `${root}/download/v${version}`;
  const tag = `alcovego-android-v${version}`;
  const android = `${root}/download/${tag}`;
  const file = `AlcoveGO-${version}-official.apk`;
  const files = [`alcove-${version}-arm64.dmg`, `alcove-${version}-amd64.dmg`, `alcove-setup-${version}-amd64.exe`];
  const requests = [];
  t.mock.method(globalThis, 'fetch', async (url, { method = 'GET' }) => {
    requests.push(url);
    if (url === `${root}/latest/download/update-darwin-arm64.json`) {
      return Response.json({ version, date: '2026-01-01T00:00:00Z' });
    }
    if (url === `${desktop}/SHA256SUMS`) {
      return new Response(files.map(f => `${digest}  ${f}`).join('\n'));
    }
    if (files.some(f => url === `${desktop}/${f}`) && method === 'HEAD') {
      return new Response(null, { headers: { 'content-length': '123' } });
    }
    if (url === `${android}/SHA256SUMS` && missing !== 'sums') {
      return new Response(checksum ?? `${digest}  ${file}\n`);
    }
    if (url === `${android}/${file}` && missing !== 'apk') return new Response(apk);
    return new Response(null, { status: 404 });
  });
  return { latestRelease, root, desktop, android, file, tag, requests };
}

for (const version of ['0.1.305', '2.0.1']) {
  test(`desktop and official Android share ${version} across the entire build`, async t => {
    const { latestRelease, root, desktop, android, file, tag, requests } = await fakeRelease(t, version);
    const release = await latestRelease();
    assert.equal(await latestRelease(), release);
    assert.equal(release.version, version);
    assert.equal(release.checksumsUrl, `${desktop}/SHA256SUMS`);
    assert.equal(release.downloads.length, 3);
    assert.equal(release.android.version, version);
    assert.equal(release.android.file, file);
    assert.equal(release.android.url, `${android}/${file}`);
    assert.equal(release.android.notes, `${root}/tag/${tag}`);
    assert.equal(release.android.size, Buffer.byteLength(pkg));
    assert.equal(release.android.sha256, digest);
    assert.match(release.android.certificate, /^[a-f0-9]{64}$/);
    assert.equal(requests.filter(url => url.includes('/latest/')).length, 1);
  });
}

const line = `${digest}  AlcoveGO-1.2.3-official.apk\n`;
for (const [reason, opts, expected] of [
  ['missing official APK', { missing: 'apk' }, /HTTP 404/],
  ['missing checksum file', { missing: 'sums' }, /HTTP 404/],
  ['preview channel', { checksum: `${digest}  AlcoveGO-1.2.3.apk` }, /没有/],
  ['different version', { checksum: line.replace('1.2.3', '1.2.2') }, /没有/],
  ['duplicate APK name', { checksum: line + line }, /重复/],
  ['incorrect bytes', { apk: 'different APK' }, /不符/],
  ['empty download', { apk: '' }, /不符/],
]) {
  test(`refuses to deploy with ${reason}`, async t => {
    const { latestRelease, requests } = await fakeRelease(t, '1.2.3', opts);
    await assert.rejects(latestRelease(), expected);
    assert.ok(requests.filter(url => url.endsWith('.apk')).every(url => url.endsWith('-official.apk')));
  });
}

test('refuses a prerelease manifest before requesting any downloads', async t => {
  const { latestRelease, requests } = await fakeRelease(t, '1.2.3-rc.1');
  await assert.rejects(latestRelease(), /不是正式版/);
  assert.equal(requests.length, 1);
});
