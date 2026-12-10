import { env, exports } from 'cloudflare:workers';
import { runDurableObjectAlarm, runInDurableObject } from 'cloudflare:test';
import { describe, expect, it } from 'vitest';
import { LIST_LIMIT, MAX_CARD_BYTES, MAX_GROUP_MEMBERS, b64decode, b64encode, concat, hex, label, listInput, sha256 } from '../src/protocol';
import { Client, type Keys, connect, desktopKeys, fromHex, newSid, punchMsg, randomSeed, registeredDesktop, stubFor } from './helpers';

// PROTOCOL.md §12; computed independently with Node's crypto.
const V = {
	accountSecret: '42'.repeat(32), // any S (PROTOCOL.md §8.1)
	gid: 'fa842a9b657ac16e3783caea0a799378591c87148329120da2611a6c4717fc52',
	groupKey: '46a5c777599b58c57e5cf4baab05349384adc187a85cc6ac660668d9daece472',
	groupSealKey: '4985842dc1b1ede5b9cc47fc77093155338ca2a92da553a1fe213db20ec8535e',
	nonce: 'aa'.repeat(32),
	listProof: '7d70750c866e862336fc3d04a1c3da3eda60175fc1a0ca74c51044439476cb6e',
	rid: '45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859',
	cardPlain:
		'{"v":1,"deviceId":"3f2a9c1e5b7d40a8b6e1c2d3f4a5b6c7","name":"Studio Mac","pub":"ebVWLo/mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ=","ts":1765324800}',
	card: 'DAwMDAwMDAwMDAwModbl8oy+n0LjlBVKZ3+Habr8zgQiaBIL4lDFFQWLU0/fTjDrB05lFBr7MhE4lRzuv/JbyECpqMX+zurpMWu0V/UWGpJ8se+6YrrTtlsOSUIXwjsnTKrPBSiGw5tMnGcMpYLx1OyB07p8Moga7xYCkMpznQNu98juwhLVwPtReVlx4O0fs0i/kotNPC2vk4TF3ZGPVv9QHuS3RkYU9wk=',
};

async function groupKeys(secret: Uint8Array) {
	return {
		gid: hex(await sha256(concat(label('group'), secret))),
		groupKey: await sha256(concat(label('group-auth'), secret)),
		sealKey: await sha256(concat(label('group-seal'), secret)),
	};
}
type G = Awaited<ReturnType<typeof groupKeys>>;

async function listProof(groupKey: Uint8Array, nonceB64: string) {
	const k = await crypto.subtle.importKey('raw', groupKey, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
	return b64encode(new Uint8Array(await crypto.subtle.sign('HMAC', k, listInput(b64decode(nonceB64)!))));
}

/** Seals a member card the way PROTOCOL.md §8.3 says. */
async function sealCard(g: G, rid: string, plain: object) {
	const key = await crypto.subtle.importKey('raw', g.sealKey, 'AES-GCM', false, ['encrypt']);
	const iv = crypto.getRandomValues(new Uint8Array(12));
	const aad = concat(label('card'), new TextEncoder().encode(g.gid), new TextEncoder().encode(rid));
	const ct = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: aad }, key, new TextEncoder().encode(JSON.stringify(plain))));
	return b64encode(concat(iv, ct));
}

async function openCard(g: G, rid: string, card: string) {
	const blob = b64decode(card)!;
	const key = await crypto.subtle.importKey('raw', g.sealKey, 'AES-GCM', false, ['decrypt']);
	const aad = concat(label('card'), new TextEncoder().encode(g.gid), new TextEncoder().encode(rid));
	const pt = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: blob.slice(0, 12), additionalData: aad }, key, blob.slice(12));
	return JSON.parse(new TextDecoder().decode(pt));
}

/** A registered desktop listed under group g. */
async function member(g: G, name: string, k?: Keys) {
	k ??= await desktopKeys(randomSeed());
	const d = await registeredDesktop(k);
	d.send({ t: 'group', gid: g.gid, groupKey: b64encode(g.groupKey), card: await sealCard(g, k.rid, { v: 1, name, pub: b64encode(k.pub), ts: 0 }) });
	expect(await d.next()).toEqual({ t: 'grouped', ok: true });
	return { k, d };
}

type Opened = { status: number; c?: undefined } | { status: 101; c: Client; hello: any };

async function openList(gid: string, ip: string): Promise<Opened> {
	const res = await exports.default.fetch(`https://signal.precinct.cloud/v1/group?gid=${gid}`, {
		headers: { Upgrade: 'websocket', 'CF-Connecting-IP': ip },
	});
	if (res.status !== 101) return { status: res.status };
	const c = new Client(res.webSocket!);
	return { status: 101, c, hello: await c.next() };
}

async function list(gid: string, groupKey: Uint8Array, ip = '198.51.100.80') {
	const o = await openList(gid, ip);
	if (!o.c) throw new Error(`list failed: ${o.status}`);
	o.c.send({ t: 'list', proof: await listProof(groupKey, o.hello.nonce) });
	const m = await o.c.next();
	await o.c.closed;
	return m;
}

const groupStub = (gid: string) => env.GROUP.get(env.GROUP.idFromName(gid)) as unknown as DurableObjectStub;

describe('group test vectors', () => {
	it('an email account group secret (PROTOCOL.md §8.1.1) derives like any S', async () => {
		const g = await groupKeys(fromHex('46c4f2cfdbcffc78d2a6602485ac4384265b1e6547adeae53c6c4e10ea476d0a'));
		expect(g.gid).toBe('56d1ec825990be96fa3a49208d84555955f93fc4fe0a97ce965c0ebfb428bbfa');
		expect(hex(g.groupKey)).toBe('a2779c63d1f6c8a5906ecb784d4ca55f5c397ba4f990a0af12991657346315eb');
		expect(hex(g.sealKey)).toBe('f1acde3d7c94a067c062d7836c1939bbcced59f79270f4d1a1cb5f3fd407ae4a');
	});

	it('derivations, list proof and card', async () => {
		const g = await groupKeys(fromHex(V.accountSecret));
		expect(g.gid).toBe(V.gid);
		expect(hex(g.groupKey)).toBe(V.groupKey);
		expect(hex(g.sealKey)).toBe(V.groupSealKey);
		expect(hex(b64decode(await listProof(g.groupKey, b64encode(fromHex(V.nonce))))!)).toBe(V.listProof);
		expect(JSON.stringify(await openCard(g, V.rid, V.card))).toBe(V.cardPlain);
	});
});

describe('account group', () => {
	it('lists the account desktops, whose cards lead to the existing punch flow', async () => {
		const g = await groupKeys(randomSeed());
		const a = await member(g, 'Studio Mac');
		const b = await member(g, 'Office PC');

		const res = await list(g.gid, g.groupKey);
		expect(res.t).toBe('members');
		expect(res.members.map((m: any) => m.rid).sort()).toEqual([a.k.rid, b.k.rid].sort());

		// A device that has never paired with "Office PC" opens its card,
		// derives authKey from the public key in it, and punches as usual.
		const entry = res.members.find((m: any) => m.rid === b.k.rid);
		const card = await openCard(g, entry.rid, entry.card);
		expect(card.name).toBe('Office PC');
		const pub = b64decode(card.pub)!;
		const authKey = await sha256(concat(label('auth'), pub));
		expect(hex(await sha256(concat(label('rid'), pub)))).toBe(b.k.rid);
		const { c: phone, hello } = await connect('phone', b.k.rid, '198.51.100.81');
		phone.send(await punchMsg(authKey, hello.nonce, newSid()));
		expect((await b.d.next()).t).toBe('offer');
	});

	it('drops a desktop that goes away, and forgets the group with its last member', async () => {
		const g = await groupKeys(randomSeed());
		const a = await member(g, 'a');
		const b = await member(g, 'b');
		a.d.close();
		await a.d.closed;
		await new Promise((r) => setTimeout(r, 50));
		expect((await list(g.gid, g.groupKey)).members.map((m: any) => m.rid)).toEqual([b.k.rid]);

		b.d.close();
		await b.d.closed;
		await new Promise((r) => setTimeout(r, 50));
		expect(await list(g.gid, g.groupKey)).toEqual({ t: 'error', code: 'unavailable' });
		const stored = await runInDurableObject(groupStub(g.gid), async (_, s) => (await s.storage.list()).size);
		expect(stored).toBe(0);
	});

	it('a replaced registration takes the old card with it; the new one lists itself again', async () => {
		const g = await groupKeys(randomSeed());
		const a = await member(g, 'a');
		const again = await registeredDesktop(a.k);
		expect(await a.d.next()).toEqual({ t: 'error', code: 'replaced' });
		expect(await list(g.gid, g.groupKey)).toEqual({ t: 'error', code: 'unavailable' });
		again.send({ t: 'group', gid: g.gid, groupKey: b64encode(g.groupKey), card: await sealCard(g, a.k.rid, { v: 1 }) });
		expect(await again.next()).toEqual({ t: 'grouped', ok: true });
		expect((await list(g.gid, g.groupKey)).members).toHaveLength(1);
	});

	it('an expired member is pruned', async () => {
		const g = await groupKeys(randomSeed());
		const a = await member(g, 'a');
		await runInDurableObject(groupStub(g.gid), async (_, s) => {
			const key = `m:${a.k.rid}`;
			await s.storage.put(key, { ...(await s.storage.get<any>(key)), expires: Date.now() - 1 });
		});
		await runDurableObjectAlarm(groupStub(g.gid));
		expect(await list(g.gid, g.groupKey)).toEqual({ t: 'error', code: 'unavailable' });
	});

	it('a desktop that stopped pinging leaves the group', async () => {
		const g = await groupKeys(randomSeed());
		const a = await member(g, 'a');
		await runInDurableObject(stubFor(a.k.rid), (_, state) => {
			for (const ws of state.getWebSockets('desktop')) ws.serializeAttachment({ ...ws.deserializeAttachment(), registeredAt: Date.now() - 200_000 });
		});
		const { c, hello } = await connect('phone', a.k.rid, '198.51.100.82');
		c.send(await punchMsg(a.k.authKey, hello.nonce, newSid()));
		expect(await c.next()).toEqual({ t: 'error', code: 'unavailable' });
		await new Promise((r) => setTimeout(r, 50));
		expect(await list(g.gid, g.groupKey)).toEqual({ t: 'error', code: 'unavailable' });
	});
});

describe('outsiders cannot list', () => {
	it('same answer for an unknown group and a wrong proof', async () => {
		const g = await groupKeys(randomSeed());
		await member(g, 'a');
		const stranger = await groupKeys(randomSeed());
		const wrong = await list(g.gid, stranger.groupKey, '198.51.100.83');
		const unknown = await list(stranger.gid, stranger.groupKey, '198.51.100.83');
		expect(wrong).toEqual({ t: 'error', code: 'unavailable' });
		expect(unknown).toEqual(wrong);
	});

	it('a proof is bound to the connection nonce', async () => {
		const g = await groupKeys(randomSeed());
		await member(g, 'a');
		const first = await openList(g.gid, '198.51.100.84');
		const replay = await openList(g.gid, '198.51.100.84');
		if (!first.c || !replay.c) throw new Error('upgrade');
		replay.c.send({ t: 'list', proof: await listProof(g.groupKey, first.hello.nonce) });
		expect(await replay.c.next()).toEqual({ t: 'error', code: 'unavailable' });
	});

	it('a second key cannot join an existing group', async () => {
		const g = await groupKeys(randomSeed());
		await member(g, 'a');
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		d.send({ t: 'group', gid: g.gid, groupKey: b64encode((await groupKeys(randomSeed())).groupKey), card: 'AAAA' });
		expect(await d.next()).toEqual({ t: 'grouped', ok: false, code: 'conflict' });
		// Still registered for paired devices.
		const { c, hello } = await connect('phone', k.rid, '198.51.100.85');
		c.send(await punchMsg(k.authKey, hello.nonce, newSid()));
		expect((await d.next()).t).toBe('offer');
	});
});

describe('group limits', () => {
	it('caps members per group', async () => {
		const g = await groupKeys(randomSeed());
		for (let i = 0; i < MAX_GROUP_MEMBERS; i++) await member(g, `d${i}`);
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		d.send({ t: 'group', gid: g.gid, groupKey: b64encode(g.groupKey), card: 'AAAA' });
		expect(await d.next()).toEqual({ t: 'grouped', ok: false, code: 'full' });
	});

	it('limits listing per group', async () => {
		const g = await groupKeys(randomSeed());
		await member(g, 'a');
		let last: any;
		for (let i = 0; i <= LIST_LIMIT.max; i++) last = await list(g.gid, g.groupKey, `192.0.2.${150 + (i % 50)}`);
		expect(last).toEqual({ t: 'error', code: 'rate_limited' });
	});

	it('limits listing per client address', async () => {
		let limited = false;
		for (let i = 0; i < 61 && !limited; i++) {
			const o = await openList((await groupKeys(randomSeed())).gid, '2001:db8:99:1::1');
			if (o.status === 429) limited = true;
			else o.c?.close();
		}
		expect(limited).toBe(true);
	});

	it('rejects malformed requests', async () => {
		expect((await openList('nope', '198.51.100.86')).status).toBe(400);

		const k = await desktopKeys(randomSeed());
		const { c } = await connect('desktop', k.rid);
		c.send({ t: 'group', gid: '0'.repeat(64), groupKey: b64encode(new Uint8Array(32)), card: 'AAAA' });
		expect(await c.next()).toEqual({ t: 'error', code: 'bad_request' }); // not registered yet

		const d = await registeredDesktop(await desktopKeys(randomSeed()));
		d.send({ t: 'group', gid: '0'.repeat(64), groupKey: b64encode(new Uint8Array(32)), card: b64encode(new Uint8Array(MAX_CARD_BYTES + 1)) });
		expect(await d.next()).toEqual({ t: 'error', code: 'bad_request' });

		const g = await groupKeys(randomSeed());
		await member(g, 'a');
		const o = await openList(g.gid, '198.51.100.86');
		if (!o.c) throw new Error('upgrade');
		o.c.send({ t: 'members' });
		expect(await o.c.next()).toEqual({ t: 'error', code: 'bad_request' });
	});
});
