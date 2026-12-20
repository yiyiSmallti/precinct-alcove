// Wire constants and the few crypto checks the service does. See PROTOCOL.md.

export const PROTOCOL_VERSION = 1;

/** Largest text frame accepted from a client, in bytes (UTF-8). Sized to carry encrypted WebRTC SDPs. */
export const MAX_FRAME_BYTES = 16 * 1024;
/** Largest decoded `sealed` blob (nonce + ciphertext + tag). */
export const MAX_SEALED_BYTES = 8 * 1024;

/** A desktop must send `register` within this long of connecting. */
export const REGISTER_DEADLINE_MS = 10_000;
/** A phone must be done (punch sent and answered) within this long of connecting. */
export const PHONE_DEADLINE_MS = 15_000;
/** A registered desktop connection is closed after this long; it reconnects. */
export const DESKTOP_SESSION_MS = 24 * 60 * 60 * 1000;
/** A desktop that has not pinged for this long is treated as gone. */
export const DESKTOP_STALE_MS = 150_000;
/** The rid → key binding is forgotten this long after the last registration. */
export const BINDING_TTL_MS = 30 * 24 * 60 * 60 * 1000;

/** Per-rid limits (sliding window). */
export const PUNCH_LIMIT = { max: 12, windowMs: 60_000 };
export const REGISTER_LIMIT = { max: 6, windowMs: 60_000 };
/** Phones waiting on one desktop at the same time. */
export const MAX_PENDING_PHONES = 4;

export const RID_RE = /^[0-9a-f]{64}$/;

// --- relay (PROTOCOL.md §7) ---------------------------------------------

/** Both sides must join a relay session within this long of it being issued. */
export const RELAY_JOIN_MS = 15_000;
/** Relay sessions (pending or active) per rid at the same time. */
export const MAX_RELAYS = 2;
/** `relay` requests per rid (sliding window), counted apart from punches. */
export const RELAY_LIMIT = { max: 12, windowMs: 60_000 };
/** Largest binary frame a relay side may send. */
export const MAX_RELAY_FRAME = 64 * 1024;
/** Per side: sustained bytes/s and burst, sustained frames/s and burst. */
export const RELAY_BYTES = { rate: 64 * 1024, burst: 1024 * 1024 };
export const RELAY_FRAMES = { rate: 50, burst: 500 };
/** Bytes through one session, both directions together. */
export const RELAY_SESSION_BYTES = 256 * 1024 * 1024;
/** Closed when no data frame went either way for this long. */
export const RELAY_IDLE_MS = 15 * 60 * 1000;
/** A side that sent neither data nor `ping` for this long is gone. */
export const RELAY_STALE_MS = 150_000;
/** Hard cap on one session's length. */
export const RELAY_MAX_MS = 12 * 60 * 60 * 1000;
/** How often the object checks idle/stale relay sessions. */
export const RELAY_CHECK_MS = 60_000;

// --- account groups (PROTOCOL.md §8) -------------------------------------

/** Desktops listed under one account group at the same time. */
export const MAX_GROUP_MEMBERS = 16;
/** Largest decoded member card (nonce + ciphertext + tag). */
export const MAX_CARD_BYTES = 512;
/** `list` requests per group (sliding window). */
export const LIST_LIMIT = { max: 30, windowMs: 60_000 };
/** `group` messages per rid (sliding window). */
export const GROUP_JOIN_LIMIT = { max: 6, windowMs: 60_000 };
/** A lister must send `list` within this long of connecting. */
export const LIST_DEADLINE_MS = 10_000;

export const GID_RE = RID_RE;

/** Bytes a lister MACs with groupKey in `list`. */
export function listInput(nonce: Uint8Array): Uint8Array {
	return concat(label('list'), nonce);
}

export const SID_HEX_RE = /^[0-9a-f]{32}$/;
export const TOKEN_HEX_RE = /^[0-9a-f]{64}$/;

const enc = new TextEncoder();

export function label(name: string): Uint8Array {
	return enc.encode(`alcove-signal/1 ${name}\0`);
}

export function concat(...parts: Uint8Array[]): Uint8Array {
	const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
	let off = 0;
	for (const p of parts) {
		out.set(p, off);
		off += p.length;
	}
	return out;
}

export function b64encode(b: Uint8Array): string {
	let s = '';
	for (const x of b) s += String.fromCharCode(x);
	return btoa(s);
}

/** Strict standard base64 (with padding). Returns null on anything else. */
export function b64decode(s: unknown): Uint8Array | null {
	if (typeof s !== 'string' || s.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(s)) return null;
	try {
		const bin = atob(s);
		const out = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
		return out;
	} catch {
		return null;
	}
}

export function hex(b: Uint8Array): string {
	return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
}

export async function sha256(data: Uint8Array): Promise<Uint8Array> {
	return new Uint8Array(await crypto.subtle.digest('SHA-256', data));
}

/** Bytes the desktop signs with its signal key in `register`. */
export function registerInput(nonce: Uint8Array, rid: string, authKey: Uint8Array): Uint8Array {
	return concat(label('register'), nonce, enc.encode(rid), authKey);
}

/** Bytes the phone MACs with authKey in `relay`. */
export function relayInput(nonce: Uint8Array): Uint8Array {
	return concat(label('relay'), nonce);
}

/** Bytes the phone MACs with authKey in `punch`. */
export function punchInput(nonce: Uint8Array, sid: Uint8Array): Uint8Array {
	return concat(label('punch'), nonce, sid);
}

export async function verifyEd25519(pub: Uint8Array, sig: Uint8Array, msg: Uint8Array): Promise<boolean> {
	if (pub.length !== 32 || sig.length !== 64) return false;
	try {
		const key = await crypto.subtle.importKey('raw', pub, { name: 'Ed25519' }, false, ['verify']);
		return await crypto.subtle.verify({ name: 'Ed25519' }, key, sig, msg);
	} catch {
		return false;
	}
}

export async function verifyHmac(key: Uint8Array, mac: Uint8Array, msg: Uint8Array): Promise<boolean> {
	if (key.length !== 32 || mac.length !== 32) return false;
	const k = await crypto.subtle.importKey('raw', key, { name: 'HMAC', hash: 'SHA-256' }, false, ['verify']);
	// crypto.subtle.verify compares in constant time.
	return crypto.subtle.verify('HMAC', k, mac, msg);
}

export function equalBytes(a: Uint8Array, b: Uint8Array): boolean {
	if (a.length !== b.length) return false;
	let d = 0;
	for (let i = 0; i < a.length; i++) d |= a[i] ^ b[i];
	return d === 0;
}

/**
 * Rate-limit key for a client address: IPv4 as is, IPv6 by its /64 (one
 * home or phone usually owns a whole /64).
 */
export function ipKey(ip: string): string {
	if (!ip.includes(':')) return ip;
	const [head, tail] = ip.split('::');
	const h = head ? head.split(':') : [];
	const t = tail !== undefined ? (tail ? tail.split(':') : []) : [];
	const groups = tail !== undefined ? [...h, ...Array(8 - h.length - t.length).fill('0'), ...t] : h;
	return groups
		.slice(0, 4)
		.map((g) => (parseInt(g || '0', 16) || 0).toString(16))
		.join(':') + '::/64';
}

/** Token bucket; state is plain data so it can live in a WebSocket attachment. */
export interface Bucket {
	tokens: number;
	at: number;
}

export function takeBucket(b: Bucket, cost: number, rate: number, burst: number, now: number): boolean {
	b.tokens = Math.min(burst, b.tokens + ((now - b.at) / 1000) * rate);
	b.at = now;
	if (b.tokens < cost) return false;
	b.tokens -= cost;
	return true;
}

/** Sliding-window counter kept in memory; see the note in rendezvous.ts. */
export class Window {
	private hits: number[] = [];
	constructor(private readonly max: number, private readonly windowMs: number) {}
	/** Records a hit and reports whether it is within the limit. */
	take(now: number): boolean {
		this.hits = this.hits.filter((t) => now - t < this.windowMs);
		if (this.hits.length >= this.max) return false;
		this.hits.push(now);
		return true;
	}
}
