import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from 'cloudflare:test';
import { describe, expect, it } from 'vitest';
import { MAX_RELAYS, MAX_RELAY_FRAME, RELAY_FRAMES, RELAY_SESSION_BYTES, b64decode, b64encode, hex } from '../src/protocol';
import { Client, type Keys, connect, desktopKeys, fromHex, joinRelay, randomSeed, registeredDesktop, relayMsg, stubFor } from './helpers';

const PHONE_IP = '198.51.100.50';

// PROTOCOL.md §12; computed independently with Node's crypto.
const V = {
	seed: '0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20',
	nonce: 'aa'.repeat(32),
	relayProof: '1a7f0a6cc20c26ba697feb31bccad9cb77781a8d0b7e0a845a3d3d49f28b89ce',
};

/** A registered relay-capable desktop plus a phone that asked for a session. */
async function issue(k: Keys, desktop: Client) {
	const { c: phone, hello } = await connect('phone', k.rid, PHONE_IP);
	phone.send(await relayMsg(k.authKey, hello.nonce));
	const forPhone = await phone.next();
	expect((await phone.closed).code).toBe(1000);
	const forDesktop = await desktop.next();
	return { forPhone, forDesktop };
}

async function join(rid: string, sid: string, token: string): Promise<Client> {
	const res = await joinRelay(rid, sid, token);
	if (res.status !== 101) throw new Error(`join failed: ${res.status}`);
	return new Client(res.webSocket!);
}

/** A ready relay session: both sides joined and got `ready`. */
async function session(k?: Keys) {
	k ??= await desktopKeys(randomSeed());
	const desktop = await registeredDesktop(k, '203.0.113.7', true);
	const { forPhone, forDesktop } = await issue(k, desktop);
	const p = await join(k.rid, forPhone.sid, forPhone.token);
	const d = await join(k.rid, forDesktop.sid, forDesktop.token);
	expect(await p.next()).toEqual({ t: 'ready' });
	expect(await d.next()).toEqual({ t: 'ready' });
	return { k, desktop, p, d, sid: forPhone.sid as string };
}

async function patchRelay(rid: string, patch: (a: any) => any) {
	await runInDurableObject(stubFor(rid), (_, state) => {
		for (const ws of state.getWebSockets('relay')) ws.serializeAttachment(patch(ws.deserializeAttachment()));
	});
}

const bytes = (x: unknown) => new Uint8Array(x as ArrayBuffer);

describe('relay test vector', () => {
	it('relay proof', async () => {
		const k = await desktopKeys(fromHex(V.seed));
		const m = await relayMsg(k.authKey, b64encode(fromHex(V.nonce)));
		expect(hex(b64decode(m.proof)!)).toBe(V.relayProof);
	});
});

describe('relay flow', () => {
	it('issues single-use tokens, waits for both sides, then pipes binary frames both ways', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		const { forPhone, forDesktop } = await issue(k, desktop);
		expect(forPhone).toMatchObject({ t: 'relay' });
		expect(forPhone.sid).toMatch(/^[0-9a-f]{32}$/);
		expect(forPhone.token).toMatch(/^[0-9a-f]{64}$/);
		expect(forDesktop).toMatchObject({ t: 'relay', sid: forPhone.sid, ip: PHONE_IP });
		expect(forDesktop.token).not.toBe(forPhone.token);

		const p = await join(k.rid, forPhone.sid, forPhone.token);
		expect(await p.quiet()).toBe(true); // no `ready` until the desktop is in
		const d = await join(k.rid, forDesktop.sid, forDesktop.token);
		expect(await p.next()).toEqual({ t: 'ready' });
		expect(await d.next()).toEqual({ t: 'ready' });

		const up = crypto.getRandomValues(new Uint8Array(1500));
		p.ws.send(up);
		expect(bytes(await d.next())).toEqual(up);
		const down = crypto.getRandomValues(new Uint8Array(40_000));
		d.ws.send(down);
		expect(bytes(await p.next())).toEqual(down);

		// Keepalive is answered without reaching the pipe.
		p.send('ping');
		expect(await p.next()).toBe('pong');

		// The signaling socket stays up alongside.
		expect(await desktop.quiet()).toBe(true);

		// Either side leaving ends it for both, and the tokens are spent.
		p.close();
		expect(await d.next()).toEqual({ t: 'error', code: 'peer_closed' });
		expect((await d.closed).code).toBe(1000);
		expect((await joinRelay(k.rid, forPhone.sid, forPhone.token)).status).toBe(403);
		expect((await joinRelay(k.rid, forDesktop.sid, forDesktop.token)).status).toBe(403);
		const left = await runInDurableObject(stubFor(k.rid), async (_, s) => (await s.storage.list({ prefix: 'relay:' })).size);
		expect(left).toBe(0);
	});

	it('keeps going after the desktop signaling socket closes', async () => {
		const { desktop, p, d } = await session();
		desktop.close();
		await desktop.closed;
		p.ws.send(new Uint8Array([1, 2, 3]));
		expect(bytes(await d.next())).toEqual(new Uint8Array([1, 2, 3]));
	});

	it('survives hibernation', async () => {
		const { k, p, d } = await session();
		await evictDurableObject(stubFor(k.rid));
		d.ws.send(new Uint8Array([9, 8, 7]));
		expect(bytes(await p.next())).toEqual(new Uint8Array([9, 8, 7]));
	});
});

describe('relay auth', () => {
	it('needs a pairing proof, and a desktop that accepts relays', async () => {
		const k = await desktopKeys(randomSeed());
		const stranger = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);

		let { c, hello } = await connect('phone', k.rid, PHONE_IP);
		c.send(await relayMsg(stranger.authKey, hello.nonce));
		expect(await c.next()).toEqual({ t: 'error', code: 'unavailable' });

		({ c, hello } = await connect('phone', k.rid, PHONE_IP));
		c.send(await relayMsg(k.authKey, hello.nonce));
		expect(await c.next()).toEqual({ t: 'error', code: 'no_relay' });
		expect(await desktop.quiet()).toBe(true);
	});

	it('refuses wrong, swapped, reused and malformed tokens', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		const a = await issue(k, desktop);
		const b = await issue(k, desktop);

		expect((await joinRelay(k.rid, a.forPhone.sid, 'ab'.repeat(32))).status).toBe(403);
		expect((await joinRelay(k.rid, a.forPhone.sid, b.forPhone.token)).status).toBe(403);
		expect((await joinRelay((await desktopKeys(randomSeed())).rid, a.forPhone.sid, a.forPhone.token)).status).toBe(403);
		expect((await joinRelay(k.rid, 'xyz', a.forPhone.token)).status).toBe(400);
		expect((await joinRelay(k.rid, a.forPhone.sid, 'short')).status).toBe(400);

		const p = await join(k.rid, a.forPhone.sid, a.forPhone.token);
		expect((await joinRelay(k.rid, a.forPhone.sid, a.forPhone.token)).status).toBe(403);
		p.close();
	});

	it('caps concurrent sessions per desktop', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		for (let i = 0; i < MAX_RELAYS; i++) await issue(k, desktop);
		const { c, hello } = await connect('phone', k.rid, PHONE_IP);
		c.send(await relayMsg(k.authKey, hello.nonce));
		expect(await c.next()).toEqual({ t: 'error', code: 'busy' });
	});
});

describe('relay limits', () => {
	it('refuses data before ready and text frames', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		const { forPhone } = await issue(k, desktop);
		const p = await join(k.rid, forPhone.sid, forPhone.token);
		p.ws.send(new Uint8Array([1]));
		expect(await p.next()).toEqual({ t: 'error', code: 'bad_request' });

		const s = await session();
		s.p.send('{"t":"hi"}');
		expect(await s.p.next()).toEqual({ t: 'error', code: 'bad_request' });
		expect(await s.d.next()).toEqual({ t: 'error', code: 'bad_request' });
	});

	it('closes both sides on an oversized frame', async () => {
		const { p, d } = await session();
		p.ws.send(new Uint8Array(MAX_RELAY_FRAME + 1));
		expect(await p.next()).toEqual({ t: 'error', code: 'too_large' });
		expect(await d.next()).toEqual({ t: 'error', code: 'too_large' });
		expect((await d.closed).code).toBe(1009);
	});

	it('limits bytes per second beyond the burst', async () => {
		const { p, d } = await session();
		// 17 full frames = 1088 KiB, over the 1 MiB burst.
		for (let i = 0; i < 17; i++) p.ws.send(new Uint8Array(MAX_RELAY_FRAME));
		let m: any;
		do m = await d.next();
		while (typeof m !== 'object' || m === null || !('t' in m));
		expect(m).toEqual({ t: 'error', code: 'rate_limited' });
	});

	it('limits frames per second beyond the burst', async () => {
		const { p, d } = await session();
		for (let i = 0; i <= RELAY_FRAMES.burst + 200; i++) p.ws.send(new Uint8Array([i & 0xff]));
		let m: any;
		do m = await d.next();
		while (!(m && typeof m === 'object' && 't' in m));
		expect(m).toEqual({ t: 'error', code: 'rate_limited' });
	});

	it('ends a session over its byte quota', async () => {
		const { k, p, d } = await session();
		await patchRelay(k.rid, (a) => ({ ...a, sent: RELAY_SESSION_BYTES / 2 }));
		p.ws.send(new Uint8Array(10));
		expect(await p.next()).toEqual({ t: 'error', code: 'quota' });
		expect(await d.next()).toEqual({ t: 'error', code: 'quota' });
	});
});

describe('relay timeouts', () => {
	it('drops a session the other side never joins', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		const { forPhone, forDesktop } = await issue(k, desktop);
		const p = await join(k.rid, forPhone.sid, forPhone.token);
		await patchRelay(k.rid, (a) => ({ ...a, deadline: Date.now() - 1 }));
		await runInDurableObject(stubFor(k.rid), async (_, s) => {
			const key = `relay:${forPhone.sid}`;
			await s.storage.put(key, { ...(await s.storage.get<any>(key)), expires: Date.now() - 1 });
		});
		await runDurableObjectAlarm(stubFor(k.rid));
		expect(await p.next()).toEqual({ t: 'error', code: 'timeout' });
		expect((await joinRelay(k.rid, forDesktop.sid, forDesktop.token)).status).toBe(403);
	});

	it('refuses a late join', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7', true);
		const { forPhone } = await issue(k, desktop);
		await runInDurableObject(stubFor(k.rid), async (_, s) => {
			const key = `relay:${forPhone.sid}`;
			await s.storage.put(key, { ...(await s.storage.get<any>(key)), expires: Date.now() - 1 });
		});
		expect((await joinRelay(k.rid, forPhone.sid, forPhone.token)).status).toBe(403);
		// The expired record is cleaned up and stops counting against the cap.
		await runDurableObjectAlarm(stubFor(k.rid));
		const left = await runInDurableObject(stubFor(k.rid), async (_, s) => (await s.storage.list({ prefix: 'relay:' })).size);
		expect(left).toBe(0);
	});

	it('closes an idle session', async () => {
		const { k, p, d } = await session();
		await patchRelay(k.rid, (a) => ({ ...a, lastData: Date.now() - 16 * 60_000 }));
		await runDurableObjectAlarm(stubFor(k.rid));
		expect(await p.next()).toEqual({ t: 'error', code: 'idle' });
		expect(await d.next()).toEqual({ t: 'error', code: 'idle' });
	});

	it('closes a session when one side goes silent', async () => {
		const { k, p, d } = await session();
		await patchRelay(k.rid, (a) => (a.side === 'phone' ? { ...a, lastData: Date.now() - 200_000 } : a));
		await runDurableObjectAlarm(stubFor(k.rid));
		expect(await p.next()).toEqual({ t: 'error', code: 'stale' });
		expect(await d.next()).toEqual({ t: 'error', code: 'stale' });
	});

	it('ends a session at its maximum length', async () => {
		const { k, d } = await session();
		await patchRelay(k.rid, (a) => ({ ...a, deadline: Date.now() - 1 }));
		await runDurableObjectAlarm(stubFor(k.rid));
		expect(await d.next()).toEqual({ t: 'error', code: 'expired' });
	});
});
