import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from 'cloudflare:test';
import { describe, expect, it } from 'vitest';
import { BINDING_TTL_MS, MAX_SEALED_BYTES, PUNCH_LIMIT, b64decode, b64encode, concat, hex, ipKey, label } from '../src/protocol';
import {
	connect,
	desktopKeys,
	fromHex,
	newSid,
	punchMsg,
	randomSeed,
	registerMsg,
	registeredDesktop,
	stubFor,
	upgrade,
} from './helpers';

// Published in PROTOCOL.md §12; computed independently with Node's crypto.
const V = {
	seed: '0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20',
	pub: '79b5562e8fe654f94078b112e8a98ba7901f853ae695bed7e0e3910bad049664',
	rid: '45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859',
	authKey: 'cfaa62b0983398fce8ef824df28a0dd02526bfe30bc586986b521230a8f24bc1',
	sealKey: '95717c0db647c83fbe8c37526790d429585b025cba7c3ee5b83b9c622b6c233b',
	sigPub: 'dd6ec33f159c6d6c550171d671a07921d702c2d231a710ce0c7a0fbbfdd46d1d',
	nonce: 'aa'.repeat(32),
	sid: '55'.repeat(16),
	registerSig:
		'297de340227e657bd9b72cd3f763d22575035bc1e18d0b3dba2a26e5cbff56e01fe19f176131568e956bf94d3f7d33a605a1eb3014672a9c770d9c308abe0204',
	punchProof: '145f8ef4c9932b02fa6bea81054ac3ae8f982efe3a7ea1d2ed19f7c0caff80a4',
	sealed:
		'DAwMDAwMDAwMDAwMT/H3wYMVXIlFbL83SknhMMlZ2p+I0ERYS2wk0iedz3CCJeDgfm5XSkA3M22+INT0TnH6SIu0y9YluDaRUosr4C8/2NETjLgtX7/3TE50j46+PsBfaWTeNOGpnHILg1MlT/orz7SUA6OiDT4cxPLiVg==',
	sealedPlain: '{"v":1,"ts":1765324800,"addrs":["203.0.113.7:41641","[2001:db8::7]:41641","192.168.1.20:41641"]}',
};

describe('test vectors', () => {
	it('derivations match', async () => {
		const k = await desktopKeys(fromHex(V.seed));
		expect(hex(k.pub)).toBe(V.pub);
		expect(k.rid).toBe(V.rid);
		expect(hex(k.authKey)).toBe(V.authKey);
		expect(hex(k.sealKey)).toBe(V.sealKey);
		expect(hex(k.sigPub)).toBe(V.sigPub);
		const reg = await registerMsg(k, b64encode(fromHex(V.nonce)));
		expect(hex(b64decode(reg.sig)!)).toBe(V.registerSig);
		const p = await punchMsg(k.authKey, b64encode(fromHex(V.nonce)), fromHex(V.sid));
		expect(hex(b64decode(p.proof)!)).toBe(V.punchProof);
	});

	it('sealed candidates open with the seal key', async () => {
		const blob = b64decode(V.sealed)!;
		const key = await crypto.subtle.importKey('raw', fromHex(V.sealKey), 'AES-GCM', false, ['decrypt']);
		const aad = concat(label('offer'), new TextEncoder().encode(V.rid), fromHex(V.sid));
		const pt = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: blob.slice(0, 12), additionalData: aad }, key, blob.slice(12));
		expect(new TextDecoder().decode(pt)).toBe(V.sealedPlain);
	});

	it('ipKey groups IPv6 by /64', () => {
		expect(ipKey('203.0.113.7')).toBe('203.0.113.7');
		expect(ipKey('2001:db8:1:2:aaaa::1')).toBe('2001:db8:1:2::/64');
		expect(ipKey('2001:db8::1')).toBe('2001:db8:0:0::/64');
		expect(ipKey('2001:0db8:0001:0002:0:0:0:9')).toBe('2001:db8:1:2::/64');
	});
});

describe('http', () => {
	it('rejects other paths, non-upgrades and malformed rids', async () => {
		const k = await desktopKeys(randomSeed());
		const { exports } = await import('cloudflare:workers');
		expect((await exports.default.fetch('https://signal.precinct.cloud/')).status).toBe(404);
		expect((await exports.default.fetch(`https://signal.precinct.cloud/v1/phone?rid=${k.rid}`)).status).toBe(426);
		expect((await upgrade('phone', 'ABC')).status).toBe(400);
		expect((await upgrade('phone', k.rid.toUpperCase())).status).toBe(400);
	});

	it('limits new connections per client address', async () => {
		const ip = '2001:db8:77:1::5';
		let limited = false;
		for (let i = 0; i < 61 && !limited; i++) {
			const res = await upgrade('desktop', (await desktopKeys(randomSeed())).rid, i % 2 ? ip : '2001:db8:77:1::6');
			if (res.status === 429) limited = true;
			else res.webSocket!.accept(), res.webSocket!.close(1000);
		}
		expect(limited).toBe(true);
	});
});

describe('punch flow', () => {
	it('swaps sealed candidates and observed addresses, then lets the phone go', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k, '203.0.113.7');

		const { c: phone, hello } = await connect('phone', k.rid, '2001:db8:5::9');
		expect(hello).toMatchObject({ t: 'hello', v: 1, ip: '2001:db8:5::9' });
		expect(b64decode(hello.nonce)).toHaveLength(32);

		const sid = newSid();
		const offerBlob = crypto.getRandomValues(new Uint8Array(200));
		phone.send(await punchMsg(k.authKey, hello.nonce, sid, offerBlob));

		const offer = await desktop.next();
		expect(offer).toEqual({ t: 'offer', sid: b64encode(sid), sealed: b64encode(offerBlob), ip: '2001:db8:5::9' });

		const answerBlob = crypto.getRandomValues(new Uint8Array(300));
		desktop.send({ t: 'answer', sid: offer.sid, sealed: b64encode(answerBlob) });
		expect(await phone.next()).toEqual({ t: 'answer', sid: offer.sid, sealed: b64encode(answerBlob), ip: '203.0.113.7' });
		expect((await phone.closed).code).toBe(1000);

		// The desktop stays registered for the next phone.
		const again = await connect('phone', k.rid);
		again.c.send(await punchMsg(k.authKey, again.hello.nonce, newSid()));
		expect((await desktop.next()).t).toBe('offer');
	});

	it('answers keepalive pings without waking the object', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);
		desktop.send('ping');
		expect(await desktop.next()).toBe('pong');
	});

	it('survives hibernation', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);
		await evictDurableObject(stubFor(k.rid));
		const { c: phone, hello } = await connect('phone', k.rid);
		phone.send(await punchMsg(k.authKey, hello.nonce, newSid()));
		const offer = await desktop.next();
		expect(offer.t).toBe('offer');
		desktop.send({ t: 'answer', sid: offer.sid, sealed: b64encode(new Uint8Array(8)) });
		expect((await phone.next()).t).toBe('answer');
	});
});

describe('phones that cannot prove pairing learn nothing', () => {
	async function attempt(rid: string, authKey: Uint8Array) {
		const { c, hello } = await connect('phone', rid);
		c.send(await punchMsg(authKey, hello.nonce, newSid()));
		const m = await c.next();
		return { m, close: await c.closed };
	}

	it('same answer for unknown, offline and wrong proof', async () => {
		const known = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(known);
		const stranger = await desktopKeys(randomSeed());

		const wrongProof = await attempt(known.rid, stranger.authKey);
		const unknown = await attempt(stranger.rid, stranger.authKey);
		expect(wrongProof).toEqual(unknown);
		expect(wrongProof.m).toEqual({ t: 'error', code: 'unavailable' });
		expect(await desktop.quiet()).toBe(true); // nothing reached the desktop

		desktop.close();
		await desktop.closed;
		const offline = await attempt(known.rid, known.authKey);
		expect(offline).toEqual(unknown);
	});

	it('a proof is bound to the connection nonce', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);
		const first = await connect('phone', k.rid);
		const replay = await connect('phone', k.rid);
		const sid = newSid();
		replay.c.send(await punchMsg(k.authKey, first.hello.nonce, sid));
		expect(await replay.c.next()).toEqual({ t: 'error', code: 'unavailable' });
		expect(await desktop.quiet()).toBe(true);
		first.c.close();
	});
});

describe('desktop registration', () => {
	it('needs a signature over this connection nonce', async () => {
		const k = await desktopKeys(randomSeed());
		const a = await connect('desktop', k.rid);
		const b = await connect('desktop', k.rid);
		b.c.send(await registerMsg(k, a.hello.nonce)); // replayed from another connection
		expect(await b.c.next()).toEqual({ t: 'error', code: 'bad_signature' });
		a.c.send(await registerMsg(k, a.hello.nonce, '0'.repeat(64))); // signed for a different rid
		expect(await a.c.next()).toEqual({ t: 'error', code: 'bad_signature' });
	});

	it('binds the rid to the first key until the binding expires', async () => {
		const k = await desktopKeys(randomSeed());
		const squatter = { ...(await desktopKeys(randomSeed())), rid: k.rid };
		const desktop = await registeredDesktop(k);
		desktop.close();
		await desktop.closed;

		const { c, hello } = await connect('desktop', k.rid);
		c.send(await registerMsg(squatter, hello.nonce));
		expect(await c.next()).toEqual({ t: 'error', code: 'conflict' });

		await runInDurableObject(stubFor(k.rid), async (_, state) => {
			const b = (await state.storage.get<any>('binding'))!;
			await state.storage.put('binding', { ...b, lastSeen: Date.now() - BINDING_TTL_MS - 1 });
		});
		// Drop the in-memory copy so the object reads the aged binding back.
		await evictDurableObject(stubFor(k.rid));
		const fresh = await connect('desktop', k.rid);
		fresh.c.send(await registerMsg(squatter, fresh.hello.nonce));
		expect((await fresh.c.next()).t).toBe('registered');
	});

	it('the newest registration replaces the old connection', async () => {
		const k = await desktopKeys(randomSeed());
		const old = await registeredDesktop(k);
		const cur = await registeredDesktop(k);
		expect(await old.next()).toEqual({ t: 'error', code: 'replaced' });
		expect((await old.closed).code).toBe(1000);

		const { c: phone, hello } = await connect('phone', k.rid);
		phone.send(await punchMsg(k.authKey, hello.nonce, newSid()));
		expect((await cur.next()).t).toBe('offer');
	});

	it('limits registrations per rid', async () => {
		const k = await desktopKeys(randomSeed());
		let last: any;
		for (let i = 0; i < 7; i++) {
			const { c, hello } = await connect('desktop', k.rid, `192.0.2.${i}`);
			c.send(await registerMsg(k, hello.nonce));
			last = await c.next();
		}
		expect(last).toEqual({ t: 'error', code: 'rate_limited' });
	});
});

describe('limits', () => {
	it('closes on frames over MAX_FRAME_BYTES', async () => {
		const k = await desktopKeys(randomSeed());
		const { c } = await connect('phone', k.rid);
		c.send('{"t":"punch","x":"' + 'a'.repeat(17_000) + '"}');
		expect(await c.next()).toEqual({ t: 'error', code: 'too_large' });
		expect((await c.closed).code).toBe(1009);
	});

	it('rejects oversized sealed blobs', async () => {
		const k = await desktopKeys(randomSeed());
		await registeredDesktop(k);
		const { c, hello } = await connect('phone', k.rid);
		// MAX_SEALED_BYTES + 1 bytes of base64 is ~11 KiB: under the 16 KiB frame cap, over the 8 KiB blob cap.
		c.send(await punchMsg(k.authKey, hello.nonce, newSid(), new Uint8Array(MAX_SEALED_BYTES + 1)));
		expect(await c.next()).toEqual({ t: 'error', code: 'bad_request' });
	});

	it('limits punches per rid', async () => {
		const k = await desktopKeys(randomSeed());
		const stranger = await desktopKeys(randomSeed());
		const codes: string[] = [];
		for (let i = 0; i <= PUNCH_LIMIT.max; i++) {
			const { c, hello } = await connect('phone', k.rid, `192.0.2.${100 + i}`);
			c.send(await punchMsg(stranger.authKey, hello.nonce, newSid()));
			codes.push((await c.next()).code);
			await c.closed;
		}
		expect(codes.at(-1)).toBe('rate_limited');
		expect(codes.slice(0, -1).every((x) => x === 'unavailable')).toBe(true);
	});

	it('relays nothing but offer and answer', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);

		// A phone may send exactly one punch.
		const p = await connect('phone', k.rid);
		p.c.send(await punchMsg(k.authKey, p.hello.nonce, newSid()));
		await desktop.next();
		p.c.send({ t: 'answer', sid: b64encode(newSid()), sealed: 'AAAA' });
		expect(await p.c.next()).toEqual({ t: 'error', code: 'bad_request' });

		// A desktop's answer to nobody goes nowhere and does not cost it its connection.
		desktop.send({ t: 'answer', sid: b64encode(newSid()), sealed: 'AAAA' });
		desktop.send('ping');
		expect(await desktop.next()).toBe('pong');

		// Anything else from a desktop closes it.
		desktop.send({ t: 'offer', sid: b64encode(newSid()), sealed: 'AAAA' });
		expect(await desktop.next()).toEqual({ t: 'error', code: 'bad_request' });

		// Binary frames are refused.
		const q = await connect('phone', k.rid);
		q.c.ws.send(new Uint8Array([1, 2, 3]));
		expect(await q.c.next()).toEqual({ t: 'error', code: 'bad_request' });
	});

	it('an unregistered desktop cannot answer', async () => {
		const k = await desktopKeys(randomSeed());
		const { c } = await connect('desktop', k.rid);
		c.send({ t: 'answer', sid: b64encode(newSid()), sealed: 'AAAA' });
		expect(await c.next()).toEqual({ t: 'error', code: 'bad_request' });
	});
});

describe('expiry', () => {
	async function ageSockets(rid: string, patch: (att: any) => any) {
		await runInDurableObject(stubFor(rid), (_, state) => {
			for (const ws of state.getWebSockets()) ws.serializeAttachment(patch(ws.deserializeAttachment()));
		});
	}

	it('drops a desktop that never registers, and a phone that never finishes', async () => {
		const k = await desktopKeys(randomSeed());
		const { c: d } = await connect('desktop', k.rid);
		const { c: p } = await connect('phone', k.rid);
		await ageSockets(k.rid, (a) => ({ ...a, deadline: Date.now() - 1 }));
		expect(await runDurableObjectAlarm(stubFor(k.rid))).toBe(true);
		expect(await d.next()).toEqual({ t: 'error', code: 'timeout' });
		expect(await p.next()).toEqual({ t: 'error', code: 'timeout' });
	});

	it('ends a desktop session after its lifetime', async () => {
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		await ageSockets(k.rid, (a) => ({ ...a, deadline: Date.now() - 1 }));
		await runDurableObjectAlarm(stubFor(k.rid));
		expect(await d.next()).toEqual({ t: 'error', code: 'expired' });
		expect((await d.closed).code).toBe(1000);
	});

	it('forgets the binding after its ttl', async () => {
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		d.close();
		await d.closed;
		const stub = stubFor(k.rid);
		await runInDurableObject(stub, async (inst: any, state) => {
			const b = (await state.storage.get<any>('binding'))!;
			inst.binding = { ...b, lastSeen: Date.now() - BINDING_TTL_MS - 1 };
			await state.storage.put('binding', inst.binding);
			await state.storage.setAlarm(Date.now());
		});
		await runDurableObjectAlarm(stub);
		const left: unknown = await runInDurableObject(stub, async (_, state) => (await state.storage.get('binding')) ?? null);
		expect(left).toBeNull();
	});

	it('treats a desktop that stopped pinging as gone', async () => {
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		await ageSockets(k.rid, (a) => ({ ...a, registeredAt: Date.now() - 200_000 }));
		const { c: p, hello } = await connect('phone', k.rid);
		p.send(await punchMsg(k.authKey, hello.nonce, newSid()));
		expect(await p.next()).toEqual({ t: 'error', code: 'unavailable' });
		expect(await d.next()).toEqual({ t: 'error', code: 'stale' });
	});

	it('tells a waiting phone at once when the desktop leaves', async () => {
		const k = await desktopKeys(randomSeed());
		const d = await registeredDesktop(k);
		const { c: p, hello } = await connect('phone', k.rid);
		p.send(await punchMsg(k.authKey, hello.nonce, newSid()));
		await d.next();
		d.close();
		expect(await p.next()).toEqual({ t: 'error', code: 'unavailable' });
	});
});

describe('encrypted trickle ICE', () => {
	it('relays only the negotiated sid after answer and enforces a per-direction budget', async () => {
		const k = await desktopKeys(randomSeed());
		const d = await connect('desktop', k.rid);
		d.c.send({ ...(await registerMsg(k, d.hello.nonce)), trickle: true });
		expect((await d.c.next()).t).toBe('registered');
		const p = await connect('phone', k.rid);
		p.c.send({ ...(await punchMsg(k.authKey, p.hello.nonce, newSid())), trickle: true });
		const offer = await d.c.next();
		expect(offer.trickle).toBe(true);
		const ice = { t: 'ice', sid: offer.sid, sealed: b64encode(new Uint8Array(80)) };
		d.c.send({ ...ice, t: 'answer' });
		expect((await p.c.next()).trickle).toBe(true);
		await evictDurableObject(stubFor(k.rid));
		for (let i = 0; i < 17; i++) p.c.send(ice);
		for (let i = 0; i < 16; i++) expect(await d.c.next()).toEqual(ice);
		expect(await d.c.quiet()).toBe(true);
		d.c.send(ice);
		expect(await p.c.next()).toEqual(ice);
		p.c.send({ ...ice, sid: b64encode(newSid()) });
		expect((await p.c.next()).code).toBe('bad_request');
		expect(await d.c.quiet()).toBe(true);
	});
	it('allows a legacy retry only after verifying the phone', async () => {
		const k = await desktopKeys(randomSeed());
		const desktop = await registeredDesktop(k);
		const p = await connect('phone', k.rid);
		p.c.send({ ...(await punchMsg(k.authKey, p.hello.nonce, newSid())), trickle: true });
		expect((await p.c.next()).code).toBe('legacy');
		expect(await desktop.quiet()).toBe(true);
	});
});
