// One Durable Object per rendezvous id (rid), i.e. per desktop. It holds the
// desktop's long-lived WebSocket (hibernatable, so an idle desktop costs next
// to nothing), the short-lived sockets of phones asking to reach it, and the
// two sockets of each relay session to it.
//
// Signaling relays only the `offer`/`answer`, negotiated `ice` and `relay` messages of
// PROTOCOL.md. Relay sessions pipe binary frames between a phone that proved
// pairing and the registered desktop; the frames are alcove-e2ee/1 ciphertext,
// opaque here. Relay sessions live in this same object (not one object per
// session) so the per-desktop session cap and the join tokens never leave it.

import { DurableObject } from 'cloudflare:workers';
import {
	BINDING_TTL_MS,
	type Bucket,
	DESKTOP_SESSION_MS,
	DESKTOP_STALE_MS,
	GID_RE,
	GROUP_JOIN_LIMIT,
	MAX_CARD_BYTES,
	MAX_FRAME_BYTES,
	MAX_PENDING_PHONES,
	MAX_RELAYS,
	MAX_RELAY_FRAME,
	MAX_SEALED_BYTES,
	PHONE_DEADLINE_MS,
	PROTOCOL_VERSION,
	PUNCH_LIMIT,
	REGISTER_DEADLINE_MS,
	REGISTER_LIMIT,
	RELAY_BYTES,
	RELAY_CHECK_MS,
	RELAY_FRAMES,
	RELAY_IDLE_MS,
	RELAY_JOIN_MS,
	RELAY_LIMIT,
	RELAY_MAX_MS,
	RELAY_SESSION_BYTES,
	RELAY_STALE_MS,
	Window,
	b64decode,
	b64encode,
	equalBytes,
	hex,
	punchInput,
	registerInput,
	relayInput,
	sha256,
	takeBucket,
	verifyEd25519,
	verifyHmac,
} from './protocol';

type Role = 'desktop' | 'phone';
type Side = 'phone' | 'desktop';

/** Per-socket state, kept as the WebSocket attachment so it survives hibernation. */
interface SignalAttachment {
	role: Role;
	rid: string;
	ip: string;
	nonce: string; // base64, 32 bytes
	/** When the socket must be gone: handshake deadline, or end of the desktop session. */
	deadline: number;
	/** desktop: set once `register` verified. */
	verified?: boolean;
	registeredAt?: number;
	/** desktop: said in `register` that it accepts relay sessions. */
	relay?: boolean;
	/** Explicit opt-in on register + punch. Budgets live with the phone, even across hibernation. */
	trickle?: boolean;
	answered?: boolean;
	upICE?: number;
	downICE?: number;
	/** desktop: the account group it listed itself in with `group`. */
	group?: string;
	/** phone: set once its `punch` went to the desktop. */
	sid?: string;
}

interface RelayAttachment {
	role: 'relay';
	side: Side;
	sid: string; // hex
	/** Join deadline until both sides are in, then the session's hard end. */
	deadline: number;
	ready: boolean;
	joinedAt: number;
	lastData: number;
	sent: number;
	bytes: Bucket;
	frames: Bucket;
}

type Attachment = SignalAttachment | RelayAttachment;

/** rid → desktop signal key, trust on first use, forgotten after BINDING_TTL_MS. */
interface Binding {
	sigKey: string; // base64
	authKey: string; // base64
	lastSeen: number;
}

/** A relay session issued to a phone and the desktop: storage key `relay:<sid>`. */
interface RelayRecord {
	phone: string; // hex SHA-256 of the phone's token
	desktop: string; // hex SHA-256 of the desktop's token
	expires: number; // join deadline
	joined: Partial<Record<Side, true>>;
}

const other = (s: Side): Side => (s === 'phone' ? 'desktop' : 'phone');
const att = (ws: WebSocket) => ws.deserializeAttachment() as Attachment;

export class Rendezvous extends DurableObject<Env> {
	// Rate-limit windows live in memory only. An object is evicted from memory
	// only after it has been idle, so while someone is hammering a rid the
	// windows stay put; after eviction they start fresh, which is harmless.
	private punches = new Window(PUNCH_LIMIT.max, PUNCH_LIMIT.windowMs);
	private relays = new Window(RELAY_LIMIT.max, RELAY_LIMIT.windowMs);
	private registers = new Window(REGISTER_LIMIT.max, REGISTER_LIMIT.windowMs);
	private groupJoins = new Window(GROUP_JOIN_LIMIT.max, GROUP_JOIN_LIMIT.windowMs);
	private binding: Binding | null | undefined;

	constructor(ctx: DurableObjectState, env: Env) {
		super(ctx, env);
		// Keepalives are answered by the runtime without waking the object.
		ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair('ping', 'pong'));
	}

	async fetch(req: Request): Promise<Response> {
		const role = req.headers.get('x-alcove-role');
		if (role === 'relay') return this.join(req);
		const rid = req.headers.get('x-alcove-rid') ?? '';
		const ip = req.headers.get('x-alcove-ip') ?? '';
		const now = Date.now();

		if (role === 'phone' && this.ctx.getWebSockets('phone').length >= MAX_PENDING_PHONES) {
			return new Response('busy', { status: 429 });
		}

		const { 0: client, 1: server } = new WebSocketPair();
		this.ctx.acceptWebSocket(server, [role as Role]);
		const nonce = crypto.getRandomValues(new Uint8Array(32));
		const a: SignalAttachment = {
			role: role as Role,
			rid,
			ip,
			nonce: b64encode(nonce),
			deadline: now + (role === 'desktop' ? REGISTER_DEADLINE_MS : PHONE_DEADLINE_MS),
		};
		server.serializeAttachment(a);
		server.send(JSON.stringify({ t: 'hello', v: PROTOCOL_VERSION, nonce: a.nonce, ip, trickle: true }));
		await this.scheduleAlarm(a.deadline);
		return new Response(null, { status: 101, webSocket: client });
	}

	async webSocketMessage(ws: WebSocket, raw: string | ArrayBuffer): Promise<void> {
		const a = att(ws);
		if (a.role === 'relay') return this.pipe(ws, a, raw);

		if (typeof raw !== 'string') return this.fail(ws, 'bad_request');
		if (new TextEncoder().encode(raw).length > MAX_FRAME_BYTES) return this.fail(ws, 'too_large', 1009);
		let msg: Record<string, unknown>;
		try {
			msg = JSON.parse(raw);
		} catch {
			return this.fail(ws, 'bad_request');
		}
		if (!msg || typeof msg !== 'object' || Array.isArray(msg)) return this.fail(ws, 'bad_request');

		if (msg.t === 'ice') return this.ice(ws, a, msg);
		if (a.role === 'desktop') {
			if (!a.verified && msg.t === 'register') return this.register(ws, a, msg);
			if (a.verified && msg.t === 'answer') return this.answer(ws, a, msg);
			if (a.verified && msg.t === 'group') return this.joinGroup(ws, a, msg);
		} else if (!a.sid && msg.t === 'punch') {
			return this.punch(ws, a, msg);
		} else if (!a.sid && msg.t === 'relay') {
			return this.issueRelay(ws, a, msg);
		}
		return this.fail(ws, 'bad_request');
	}

	async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
		try {
			ws.close(code === 1005 ? 1000 : code, reason);
		} catch {
			// already closed
		}
		await this.afterClose(ws);
	}

	async webSocketError(ws: WebSocket): Promise<void> {
		await this.afterClose(ws);
	}

	async alarm(): Promise<void> {
		const now = Date.now();
		const relaySessions = new Set<string>();
		for (const ws of this.ctx.getWebSockets()) {
			const a = att(ws);
			if (a.role === 'relay') {
				relaySessions.add(a.sid);
				continue;
			}
			if (a.deadline > now) continue;
			if (a.role === 'desktop' && a.verified) await this.dropDesktop(ws, 'expired');
			else this.fail(ws, 'timeout', 1000);
		}
		for (const sid of relaySessions) await this.checkRelay(sid, now);
		// Issued sessions nobody joined in time.
		for (const [key, rec] of await this.ctx.storage.list<RelayRecord>({ prefix: 'relay:' })) {
			const sid = key.slice(6);
			if (rec.expires <= now && this.ctx.getWebSockets(`r:${sid}`).length === 0) await this.ctx.storage.delete(key);
		}
		const b = await this.loadBinding();
		if (b && b.lastSeen + BINDING_TTL_MS <= now && !this.liveDesktop(now)) {
			await this.ctx.storage.delete('binding');
			this.binding = null;
		}
		await this.rescheduleAlarm();
	}

	// --- desktop ---------------------------------------------------------

	private async register(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): Promise<void> {
		const now = Date.now();
		if (!this.registers.take(now)) return this.fail(ws, 'rate_limited');
		const sigKey = b64decode(msg.sigKey);
		const authKey = b64decode(msg.authKey);
		const sig = b64decode(msg.sig);
		if (sigKey?.length !== 32 || authKey?.length !== 32 || sig?.length !== 64) return this.fail(ws, 'bad_request');
		if (msg.relay !== undefined && typeof msg.relay !== 'boolean') return this.fail(ws, 'bad_request');

		const nonce = b64decode(a.nonce)!;
		if (!(await verifyEd25519(sigKey, sig, registerInput(nonce, a.rid, authKey)))) {
			return this.fail(ws, 'bad_signature');
		}

		const prev = await this.loadBinding();
		if (prev && prev.lastSeen + BINDING_TTL_MS > now && !equalBytes(b64decode(prev.sigKey)!, sigKey)) {
			return this.fail(ws, 'conflict');
		}
		this.binding = { sigKey: b64encode(sigKey), authKey: b64encode(authKey), lastSeen: now };
		await this.ctx.storage.put('binding', this.binding);

		// One desktop per rid: the newest registration wins.
		for (const o of this.ctx.getWebSockets('desktop')) {
			if (o !== ws && (att(o) as SignalAttachment).verified) await this.dropDesktop(o, 'replaced');
		}

		a.verified = true;
		a.registeredAt = now;
		a.relay = msg.relay === true;
		a.trickle = msg.trickle === true;
		a.deadline = now + DESKTOP_SESSION_MS;
		ws.serializeAttachment(a);
		ws.send(JSON.stringify({ t: 'registered', ttl: DESKTOP_SESSION_MS / 1000 }));
		await this.scheduleAlarm(Math.min(a.deadline, now + BINDING_TTL_MS));
	}

	private async answer(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): Promise<void> {
		const sid = b64decode(msg.sid);
		const sealed = b64decode(msg.sealed);
		if (sid?.length !== 16 || !sealed || sealed.length === 0 || sealed.length > MAX_SEALED_BYTES) {
			return this.fail(ws, 'bad_request');
		}
		const sidStr = b64encode(sid);
		const phone = this.ctx.getWebSockets('phone').find((p) => (att(p) as SignalAttachment).sid === sidStr);
		// An answer for a phone that already left is dropped; nothing else is relayed.
		if (!phone) return;
		const p = att(phone) as SignalAttachment;
		if (p.answered || p.deadline <= Date.now()) return;
		p.answered = true;
		phone.serializeAttachment(p);
		phone.send(JSON.stringify({ t: 'answer', sid: sidStr, sealed: b64encode(sealed), ip: a.ip, trickle: p.trickle || undefined }));
		if (!p.trickle) phone.close(1000, 'done');
	}

	// Only the authenticated sockets of this live exchange can send candidates.
	// A late candidate must never disconnect the desktop or another phone.
	private ice(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): void {
		const up = a.role === 'phone';
		if (!a.trickle || (!up && !a.verified)) return this.fail(ws, 'bad_request');
		const sid = b64decode(msg.sid);
		const sealed = b64decode(msg.sealed);
		if (sid?.length !== 16 || !sealed || sealed.length < 28 || sealed.length > 2048) {
			return this.fail(ws, 'bad_request');
		}
		const key = b64encode(sid);
		if (up && a.sid !== key) return this.fail(ws, 'bad_request');
		const phone = up ? ws : this.ctx.getWebSockets('phone').find((p) => (att(p) as SignalAttachment).sid === key);
		const desktop = this.liveDesktop(Date.now());
		if (!phone || !desktop || (!up && ws !== desktop)) return;
		const p = att(phone) as SignalAttachment;
		if (!p.trickle || !p.answered || p.deadline <= Date.now()) return;
		const field = up ? 'upICE' : 'downICE';
		if ((p[field] ?? 0) >= 16) return;
		p[field] = (p[field] ?? 0) + 1;
		phone.serializeAttachment(p);
		const target = up ? desktop : phone;
		if (target.readyState === WebSocket.OPEN) target.send(JSON.stringify({ t: 'ice', sid: key, sealed: b64encode(sealed) }));
	}

	// --- phone -----------------------------------------------------------

	/**
	 * Checks a phone's pairing proof. Not registered, desktop offline and wrong
	 * proof all look the same, so a stranger learns nothing about whether the
	 * desktop exists or is online.
	 */
	private async provePhone(a: SignalAttachment, proof: Uint8Array, input: Uint8Array, now: number): Promise<WebSocket | null> {
		const b = await this.loadBinding();
		const desktop = this.liveDesktop(now);
		const ok = b !== null && (await verifyHmac(b64decode(b.authKey)!, proof, input));
		return ok ? desktop : null;
	}

	private async punch(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): Promise<void> {
		const now = Date.now();
		if (!this.punches.take(now)) return this.fail(ws, 'rate_limited');
		const sid = b64decode(msg.sid);
		const proof = b64decode(msg.proof);
		const sealed = b64decode(msg.sealed);
		if (sid?.length !== 16 || proof?.length !== 32 || !sealed || sealed.length === 0 || sealed.length > MAX_SEALED_BYTES) {
			return this.fail(ws, 'bad_request');
		}
		const desktop = await this.provePhone(a, proof, punchInput(b64decode(a.nonce)!, sid), now);
		if (!desktop) return this.fail(ws, 'unavailable');

		const sidStr = b64encode(sid);
		if (this.ctx.getWebSockets('phone').some((p) => (att(p) as SignalAttachment).sid === sidStr)) {
			return this.fail(ws, 'bad_request');
		}
		if (msg.trickle === true && !(att(desktop) as SignalAttachment).trickle) return this.fail(ws, 'legacy');
		a.trickle = msg.trickle === true;
		a.sid = sidStr;
		ws.serializeAttachment(a);
		desktop.send(JSON.stringify({ t: 'offer', sid: sidStr, sealed: b64encode(sealed), ip: a.ip, trickle: a.trickle || undefined }));
	}

	// --- relay -----------------------------------------------------------

	/** A paired phone asks for a relay session; both sides get a single-use token. */
	private async issueRelay(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): Promise<void> {
		const now = Date.now();
		if (!this.relays.take(now)) return this.fail(ws, 'rate_limited');
		const proof = b64decode(msg.proof);
		if (proof?.length !== 32) return this.fail(ws, 'bad_request');
		const desktop = await this.provePhone(a, proof, relayInput(b64decode(a.nonce)!), now);
		if (!desktop) return this.fail(ws, 'unavailable');
		if (!(att(desktop) as SignalAttachment).relay) return this.fail(ws, 'no_relay');

		const open = await this.ctx.storage.list<RelayRecord>({ prefix: 'relay:' });
		let live = 0;
		for (const [key, rec] of open) {
			const existingSid = key.slice(6);
			const socks = this.ctx.getWebSockets(`r:${existingSid}`);
			if (socks.length > 0) {
				await this.checkRelay(existingSid, now);
			}
			const stillOpen = this.ctx.getWebSockets(`r:${existingSid}`).length > 0;
			if (!stillOpen && rec.expires <= now) {
				await this.ctx.storage.delete(key);
				continue;
			}
			if (rec.expires > now || stillOpen) live++;
		}
		if (live >= MAX_RELAYS) return this.fail(ws, 'busy');

		const sid = hex(crypto.getRandomValues(new Uint8Array(16)));
		const phoneToken = crypto.getRandomValues(new Uint8Array(32));
		const desktopToken = crypto.getRandomValues(new Uint8Array(32));
		const rec: RelayRecord = {
			phone: hex(await sha256(phoneToken)),
			desktop: hex(await sha256(desktopToken)),
			expires: now + RELAY_JOIN_MS,
			joined: {},
		};
		await this.ctx.storage.put(`relay:${sid}`, rec);
		a.sid = sid;
		ws.serializeAttachment(a);
		desktop.send(JSON.stringify({ t: 'relay', sid, token: hex(desktopToken), ip: a.ip }));
		ws.send(JSON.stringify({ t: 'relay', sid, token: hex(phoneToken) }));
		ws.close(1000, 'done');
		await this.scheduleAlarm(rec.expires);
	}

	/** GET /v1/relay: one side joins with its token. */
	private async join(req: Request): Promise<Response> {
		const sid = req.headers.get('x-alcove-sid') ?? '';
		const token = req.headers.get('x-alcove-token') ?? '';
		const now = Date.now();
		const key = `relay:${sid}`;
		const rec = await this.ctx.storage.get<RelayRecord>(key);
		const h = hex(await sha256(fromHex(token)));
		const side: Side | null = !rec ? null : h === rec.phone ? 'phone' : h === rec.desktop ? 'desktop' : null;
		// Unknown session, wrong token, a token used twice and a late join all get the same answer.
		if (!rec || !side || rec.joined[side] || rec.expires <= now) {
			return new Response('unavailable', { status: 403 });
		}

		rec.joined[side] = true;
		await this.ctx.storage.put(key, rec);
		const { 0: client, 1: server } = new WebSocketPair();
		this.ctx.acceptWebSocket(server, ['relay', `r:${sid}`, `r:${sid}:${side}`]);
		const a: RelayAttachment = {
			role: 'relay',
			side,
			sid,
			deadline: rec.expires,
			ready: false,
			joinedAt: now,
			lastData: now,
			sent: 0,
			bytes: { tokens: RELAY_BYTES.burst, at: now },
			frames: { tokens: RELAY_FRAMES.burst, at: now },
		};
		server.serializeAttachment(a);

		const peer = this.peer(sid, side);
		if (peer) {
			for (const ws of [server, peer]) {
				const x = att(ws) as RelayAttachment;
				x.ready = true;
				x.deadline = now + RELAY_MAX_MS;
				x.lastData = now;
				ws.serializeAttachment(x);
				ws.send(JSON.stringify({ t: 'ready' }));
			}
			await this.scheduleAlarm(now + RELAY_CHECK_MS);
		} else {
			await this.scheduleAlarm(rec.expires);
		}
		return new Response(null, { status: 101, webSocket: client });
	}

	private async pipe(ws: WebSocket, a: RelayAttachment, raw: string | ArrayBuffer): Promise<void> {
		// `ping` never gets here: the runtime answers it. Any other text is a mistake.
		if (typeof raw === 'string' || !a.ready) return this.endRelay(a.sid, 'bad_request');
		const n = raw.byteLength;
		if (n > MAX_RELAY_FRAME) return this.endRelay(a.sid, 'too_large', 1009);
		const now = Date.now();
		if (
			!takeBucket(a.frames, 1, RELAY_FRAMES.rate, RELAY_FRAMES.burst, now) ||
			!takeBucket(a.bytes, n, RELAY_BYTES.rate, RELAY_BYTES.burst, now)
		) {
			return this.endRelay(a.sid, 'rate_limited');
		}
		const peer = this.peer(a.sid, a.side);
		if (!peer) return this.endRelay(a.sid, 'peer_closed', 1000);
		if (a.sent + n + (att(peer) as RelayAttachment).sent > RELAY_SESSION_BYTES) return this.endRelay(a.sid, 'quota', 1000);
		peer.send(raw);
		a.sent += n;
		a.lastData = now;
		ws.serializeAttachment(a);
	}

	private async checkRelay(sid: string, now: number): Promise<void> {
		const socks = this.ctx.getWebSockets(`r:${sid}`);
		const atts = socks.map((s) => att(s) as RelayAttachment);
		if (atts.length === 0) return;
		if (!atts[0].ready) {
			if (atts[0].deadline <= now) await this.endRelay(sid, 'timeout', 1000);
			return;
		}
		if (atts.some((x) => x.deadline <= now)) return this.endRelay(sid, 'expired', 1000);
		if (now - Math.max(...atts.map((x) => x.lastData)) > RELAY_IDLE_MS) return this.endRelay(sid, 'idle', 1000);
		for (let i = 0; i < socks.length; i++) {
			const ping = this.ctx.getWebSocketAutoResponseTimestamp(socks[i])?.getTime() ?? 0;
			if (now - Math.max(ping, atts[i].lastData) > RELAY_STALE_MS) return this.endRelay(sid, 'stale', 1000);
		}
	}

	private peer(sid: string, side: Side): WebSocket | null {
		return this.ctx.getWebSockets(`r:${sid}:${other(side)}`).find((w) => w.readyState === WebSocket.OPEN) ?? null;
	}

	/** Closes both sides of a relay session and forgets it. */
	private async endRelay(sid: string, code: string, closeCode = 1008): Promise<void> {
		for (const ws of this.ctx.getWebSockets(`r:${sid}`)) this.fail(ws, code, closeCode);
		await this.ctx.storage.delete(`relay:${sid}`);
	}

	// --- account group ---------------------------------------------------

	/** A registered desktop lists itself (sealed) under its account group. */
	private async joinGroup(ws: WebSocket, a: SignalAttachment, msg: Record<string, unknown>): Promise<void> {
		if (!this.groupJoins.take(Date.now())) return this.fail(ws, 'rate_limited');
		const gid = msg.gid;
		const groupKey = b64decode(msg.groupKey);
		const card = b64decode(msg.card);
		if (typeof gid !== 'string' || !GID_RE.test(gid) || groupKey?.length !== 32 || !card || card.length === 0 || card.length > MAX_CARD_BYTES) {
			return this.fail(ws, 'bad_request');
		}
		if (a.group && a.group !== gid) await this.leaveGroup(a);
		const res = await this.groupStub(gid).join(a.rid, a.nonce, b64encode(groupKey), b64encode(card), a.deadline);
		if (res !== 'ok') {
			a.group = undefined;
			ws.serializeAttachment(a);
			// Not an `error`: the desktop stays registered for its paired devices.
			ws.send(JSON.stringify({ t: 'grouped', ok: false, code: res }));
			return;
		}
		a.group = gid;
		ws.serializeAttachment(a);
		ws.send(JSON.stringify({ t: 'grouped', ok: true }));
	}

	private async leaveGroup(a: SignalAttachment): Promise<void> {
		if (!a.group) return;
		await this.groupStub(a.group).leave(a.rid, a.nonce);
	}

	private groupStub(gid: string) {
		return this.env.GROUP.get(this.env.GROUP.idFromName(gid));
	}

	/** Closes a registered desktop's socket and takes it off its account group. */
	private async dropDesktop(ws: WebSocket, code: string): Promise<void> {
		this.fail(ws, code, 1000);
		await this.leaveGroup(att(ws) as SignalAttachment);
	}

	// --- helpers ---------------------------------------------------------

	/** The registered desktop socket, if it has pinged recently. Closes a stale one. */
	private liveDesktop(now: number): WebSocket | null {
		for (const ws of this.ctx.getWebSockets('desktop')) {
			const a = att(ws) as SignalAttachment;
			if (!a.verified) continue;
			const ping = this.ctx.getWebSocketAutoResponseTimestamp(ws)?.getTime() ?? 0;
			if (now - Math.max(ping, a.registeredAt ?? 0) > DESKTOP_STALE_MS) {
				void this.dropDesktop(ws, 'stale');
				continue;
			}
			return ws;
		}
		return null;
	}

	private async afterClose(ws: WebSocket): Promise<void> {
		const a = ws.deserializeAttachment() as Attachment | null;
		if (a?.role === 'relay') {
			// One side left: the session is over for the other too.
			return this.endRelay(a.sid, 'peer_closed', 1000);
		}
		if (a?.role !== 'desktop' || !a.verified) return;
		await this.leaveGroup(a);
		if (this.ctx.getWebSockets('desktop').some((d) => d !== ws && (att(d) as SignalAttachment).verified)) return;
		// The desktop left: phones waiting on it get told now rather than timing out.
		// Relay sessions already joined carry on; they do not need the signaling socket.
		for (const p of this.ctx.getWebSockets('phone')) {
			if ((att(p) as SignalAttachment).sid) this.fail(p, 'unavailable', 1000);
		}
	}

	private fail(ws: WebSocket, code: string, closeCode = 1008): void {
		try {
			ws.send(JSON.stringify({ t: 'error', code }));
			ws.close(closeCode, code);
		} catch {
			// already closed
		}
	}

	private async loadBinding(): Promise<Binding | null> {
		if (this.binding === undefined) this.binding = (await this.ctx.storage.get<Binding>('binding')) ?? null;
		return this.binding;
	}

	private async scheduleAlarm(at: number): Promise<void> {
		const cur = await this.ctx.storage.getAlarm();
		if (cur === null || at < cur) await this.ctx.storage.setAlarm(at);
	}

	private async rescheduleAlarm(): Promise<void> {
		const now = Date.now();
		const times: number[] = [];
		for (const ws of this.ctx.getWebSockets()) {
			if (ws.readyState !== WebSocket.OPEN) continue;
			const a = att(ws);
			times.push(a.role === 'relay' && a.ready ? Math.min(a.deadline, now + RELAY_CHECK_MS) : a.deadline);
		}
		for (const [, rec] of await this.ctx.storage.list<RelayRecord>({ prefix: 'relay:' })) {
			if (rec.expires > now) times.push(rec.expires);
		}
		const b = await this.loadBinding();
		if (b) times.push(b.lastSeen + BINDING_TTL_MS);
		if (times.length) await this.ctx.storage.setAlarm(Math.max(now + 1000, Math.min(...times)));
	}
}

function fromHex(s: string): Uint8Array {
	return new Uint8Array((s.match(/../g) ?? []).map((x) => parseInt(x, 16)));
}
