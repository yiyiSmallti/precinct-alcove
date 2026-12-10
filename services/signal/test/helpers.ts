import { env, exports } from 'cloudflare:workers';
import { b64decode, b64encode, concat, hex, label, punchInput, registerInput, relayInput, sha256 } from '../src/protocol';

export function fromHex(s: string): Uint8Array {
	return new Uint8Array(s.match(/../g)!.map((x) => parseInt(x, 16)));
}

const PKCS8_ED25519 = fromHex('302e020100300506032b657004220420');

export async function ed25519FromSeed(seed: Uint8Array): Promise<{ priv: CryptoKey; pub: Uint8Array }> {
	const priv = await crypto.subtle.importKey('pkcs8', concat(PKCS8_ED25519, seed), { name: 'Ed25519' }, true, ['sign']);
	const jwk = (await crypto.subtle.exportKey('jwk', priv)) as JsonWebKey;
	const pub = b64decode(jwk.x!.replace(/-/g, '+').replace(/_/g, '/') + '=')!;
	return { priv, pub };
}

/** Everything a desktop (and, from `pub`, a paired phone) derives. See PROTOCOL.md §2. */
export async function desktopKeys(seed: Uint8Array) {
	const id = await ed25519FromSeed(seed);
	const sig = await ed25519FromSeed(await sha256(concat(label('sign'), seed)));
	return {
		pub: id.pub,
		rid: hex(await sha256(concat(label('rid'), id.pub))),
		authKey: await sha256(concat(label('auth'), id.pub)),
		sealKey: await sha256(concat(label('seal'), id.pub)),
		sigPriv: sig.priv,
		sigPub: sig.pub,
	};
}
export type Keys = Awaited<ReturnType<typeof desktopKeys>>;

export function randomSeed(): Uint8Array {
	return crypto.getRandomValues(new Uint8Array(32));
}

export async function registerMsg(k: Keys, nonceB64: string, rid = k.rid, relay?: boolean) {
	const sig = await crypto.subtle.sign({ name: 'Ed25519' }, k.sigPriv, registerInput(b64decode(nonceB64)!, rid, k.authKey));
	const m = { t: 'register', sigKey: b64encode(k.sigPub), authKey: b64encode(k.authKey), sig: b64encode(new Uint8Array(sig)) };
	return relay === undefined ? m : { ...m, relay };
}

export async function relayMsg(authKey: Uint8Array, nonceB64: string) {
	const key = await crypto.subtle.importKey('raw', authKey, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
	const proof = new Uint8Array(await crypto.subtle.sign('HMAC', key, relayInput(b64decode(nonceB64)!)));
	return { t: 'relay', proof: b64encode(proof) };
}

export async function punchMsg(authKey: Uint8Array, nonceB64: string, sid: Uint8Array, sealed = new Uint8Array(64)) {
	const key = await crypto.subtle.importKey('raw', authKey, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
	const proof = new Uint8Array(await crypto.subtle.sign('HMAC', key, punchInput(b64decode(nonceB64)!, sid)));
	return { t: 'punch', sid: b64encode(sid), proof: b64encode(proof), sealed: b64encode(sealed) };
}

export function newSid(): Uint8Array {
	return crypto.getRandomValues(new Uint8Array(16));
}

/** Untyped stub: the typed one makes runInDurableObject's types recurse too deep. */
export function stubFor(rid: string): DurableObjectStub {
	return env.RENDEZVOUS.get(env.RENDEZVOUS.idFromName(rid)) as unknown as DurableObjectStub;
}

type Msg = Record<string, any>;

/** A test WebSocket client with an awaitable inbox. */
export class Client {
	private inbox: (Msg | string)[] = [];
	private waiters: ((m: Msg | string) => void)[] = [];
	closed: Promise<{ code: number; reason: string }>;

	constructor(readonly ws: WebSocket) {
		ws.binaryType = 'arraybuffer';
		ws.accept();
		ws.addEventListener('message', (e) => {
			const data = typeof e.data === 'string' && e.data.startsWith('{') ? JSON.parse(e.data) : e.data;
			const w = this.waiters.shift();
			if (w) w(data);
			else this.inbox.push(data);
		});
		this.closed = new Promise((resolve) => ws.addEventListener('close', (e) => resolve({ code: e.code, reason: e.reason })));
	}

	next(timeoutMs = 2000): Promise<any> {
		const m = this.inbox.shift();
		if (m !== undefined) return Promise.resolve(m);
		return new Promise((resolve, reject) => {
			const t = setTimeout(() => reject(new Error('no message')), timeoutMs);
			this.waiters.push((x) => {
				clearTimeout(t);
				resolve(x);
			});
		});
	}

	/** Resolves true if nothing arrives within ms. */
	async quiet(ms = 200): Promise<boolean> {
		if (this.inbox.length) return false;
		return new Promise((resolve) => {
			const w = () => resolve(false);
			this.waiters.push(w);
			setTimeout(() => {
				const i = this.waiters.indexOf(w);
				if (i >= 0) {
					this.waiters.splice(i, 1);
					resolve(true);
				}
			}, ms);
		});
	}

	send(m: unknown) {
		this.ws.send(typeof m === 'string' ? m : JSON.stringify(m));
	}

	close() {
		try {
			this.ws.close(1000);
		} catch {
			// already closed
		}
	}
}

export async function upgrade(role: 'desktop' | 'phone', rid: string, ip = '198.51.100.1'): Promise<Response> {
	return exports.default.fetch(`https://signal.precinct.cloud/v1/${role}?rid=${rid}`, {
		headers: { Upgrade: 'websocket', 'CF-Connecting-IP': ip },
	});
}

export async function connect(role: 'desktop' | 'phone', rid: string, ip?: string): Promise<{ c: Client; hello: Msg }> {
	const res = await upgrade(role, rid, ip);
	if (res.status !== 101 || !res.webSocket) throw new Error(`upgrade failed: ${res.status}`);
	const c = new Client(res.webSocket);
	const hello = await c.next();
	return { c, hello };
}

/** Connects and registers a desktop; returns once `registered` arrived. */
export async function registeredDesktop(k: Keys, ip = '203.0.113.7', relay?: boolean) {
	const { c, hello } = await connect('desktop', k.rid, ip);
	c.send(await registerMsg(k, hello.nonce, k.rid, relay));
	const r = await c.next();
	if (r.t !== 'registered') throw new Error(`register failed: ${JSON.stringify(r)}`);
	return c;
}

export async function joinRelay(rid: string, sid: string, token: string, ip = '198.51.100.60'): Promise<Response> {
	return exports.default.fetch(`https://signal.precinct.cloud/v1/relay?rid=${rid}&sid=${sid}&token=${token}`, {
		headers: { Upgrade: 'websocket', 'CF-Connecting-IP': ip },
	});
}
