// One Durable Object per rendezvous id (rid), i.e. per desktop. It holds the
// desktop's long-lived WebSocket (hibernatable, so an idle desktop costs next
// to nothing) and the short-lived sockets of phones asking to punch through to
// it. The only things it relays are the `offer` and `answer` messages of
// PROTOCOL.md, each at most once per phone connection and size-capped.

import { DurableObject } from 'cloudflare:workers';
import {
	BINDING_TTL_MS,
	DESKTOP_SESSION_MS,
	DESKTOP_STALE_MS,
	MAX_FRAME_BYTES,
	MAX_PENDING_PHONES,
	MAX_SEALED_BYTES,
	PHONE_DEADLINE_MS,
	PROTOCOL_VERSION,
	PUNCH_LIMIT,
	REGISTER_DEADLINE_MS,
	REGISTER_LIMIT,
	Window,
	b64decode,
	b64encode,
	equalBytes,
	punchInput,
	registerInput,
	verifyEd25519,
	verifyHmac,
} from './protocol';

type Role = 'desktop' | 'phone';

/** Per-socket state, kept as the WebSocket attachment so it survives hibernation. */
interface Attachment {
	role: Role;
	rid: string;
	ip: string;
	nonce: string; // base64, 32 bytes
	/** When the socket must be gone: handshake deadline, or end of the desktop session. */
	deadline: number;
	/** desktop: set once `register` verified. */
	verified?: boolean;
	registeredAt?: number;
	/** phone: set once its `punch` went to the desktop. */
	sid?: string;
}

/** rid → desktop signal key, trust on first use, forgotten after BINDING_TTL_MS. */
interface Binding {
	sigKey: string; // base64
	authKey: string; // base64
	lastSeen: number;
}

export class Rendezvous extends DurableObject<Env> {
	// Rate-limit windows live in memory only. An object is evicted from memory
	// only after it has been idle, so while someone is hammering a rid the
	// windows stay put; after eviction they start fresh, which is harmless.
	private punches = new Window(PUNCH_LIMIT.max, PUNCH_LIMIT.windowMs);
	private registers = new Window(REGISTER_LIMIT.max, REGISTER_LIMIT.windowMs);
	private binding: Binding | null | undefined;

	constructor(ctx: DurableObjectState, env: Env) {
		super(ctx, env);
		// Keepalives are answered by the runtime without waking the object.
		ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair('ping', 'pong'));
	}

	async fetch(req: Request): Promise<Response> {
		const role = req.headers.get('x-alcove-role') as Role;
		const rid = req.headers.get('x-alcove-rid') ?? '';
		const ip = req.headers.get('x-alcove-ip') ?? '';
		const now = Date.now();

		if (role === 'phone' && this.ctx.getWebSockets('phone').length >= MAX_PENDING_PHONES) {
			return new Response('busy', { status: 429 });
		}

		const { 0: client, 1: server } = new WebSocketPair();
		this.ctx.acceptWebSocket(server, [role]);
		const nonce = crypto.getRandomValues(new Uint8Array(32));
		const att: Attachment = {
			role,
			rid,
			ip,
			nonce: b64encode(nonce),
			deadline: now + (role === 'desktop' ? REGISTER_DEADLINE_MS : PHONE_DEADLINE_MS),
		};
		server.serializeAttachment(att);
		server.send(JSON.stringify({ t: 'hello', v: PROTOCOL_VERSION, nonce: att.nonce, ip }));
		await this.scheduleAlarm(att.deadline);
		return new Response(null, { status: 101, webSocket: client });
	}

	async webSocketMessage(ws: WebSocket, raw: string | ArrayBuffer): Promise<void> {
		if (typeof raw !== 'string') return this.fail(ws, 'bad_request');
		if (new TextEncoder().encode(raw).length > MAX_FRAME_BYTES) return this.fail(ws, 'too_large', 1009);
		let msg: Record<string, unknown>;
		try {
			msg = JSON.parse(raw);
		} catch {
			return this.fail(ws, 'bad_request');
		}
		if (!msg || typeof msg !== 'object' || Array.isArray(msg)) return this.fail(ws, 'bad_request');

		const att = ws.deserializeAttachment() as Attachment;
		if (att.role === 'desktop') {
			if (!att.verified && msg.t === 'register') return this.register(ws, att, msg);
			if (att.verified && msg.t === 'answer') return this.answer(ws, att, msg);
		} else if (!att.sid && msg.t === 'punch') {
			return this.punch(ws, att, msg);
		}
		return this.fail(ws, 'bad_request');
	}

	async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
		try {
			ws.close(code === 1005 ? 1000 : code, reason);
		} catch {
			// already closed
		}
		this.afterClose(ws);
	}

	async webSocketError(ws: WebSocket): Promise<void> {
		this.afterClose(ws);
	}

	async alarm(): Promise<void> {
		const now = Date.now();
		for (const ws of this.ctx.getWebSockets()) {
			const att = ws.deserializeAttachment() as Attachment;
			if (att.deadline > now) continue;
			if (att.role === 'desktop' && att.verified) this.fail(ws, 'expired', 1000);
			else this.fail(ws, 'timeout', 1000);
		}
		const b = await this.loadBinding();
		if (b && b.lastSeen + BINDING_TTL_MS <= now && !this.liveDesktop(now)) {
			await this.ctx.storage.delete('binding');
			this.binding = null;
		}
		await this.rescheduleAlarm();
	}

	// --- desktop ---------------------------------------------------------

	private async register(ws: WebSocket, att: Attachment, msg: Record<string, unknown>): Promise<void> {
		const now = Date.now();
		if (!this.registers.take(now)) return this.fail(ws, 'rate_limited');
		const sigKey = b64decode(msg.sigKey);
		const authKey = b64decode(msg.authKey);
		const sig = b64decode(msg.sig);
		if (sigKey?.length !== 32 || authKey?.length !== 32 || sig?.length !== 64) return this.fail(ws, 'bad_request');

		const nonce = b64decode(att.nonce)!;
		if (!(await verifyEd25519(sigKey, sig, registerInput(nonce, att.rid, authKey)))) {
			return this.fail(ws, 'bad_signature');
		}

		const prev = await this.loadBinding();
		if (prev && prev.lastSeen + BINDING_TTL_MS > now && !equalBytes(b64decode(prev.sigKey)!, sigKey)) {
			return this.fail(ws, 'conflict');
		}
		this.binding = { sigKey: b64encode(sigKey), authKey: b64encode(authKey), lastSeen: now };
		await this.ctx.storage.put('binding', this.binding);

		// One desktop per rid: the newest registration wins.
		for (const other of this.ctx.getWebSockets('desktop')) {
			if (other !== ws && (other.deserializeAttachment() as Attachment).verified) this.fail(other, 'replaced', 1000);
		}

		att.verified = true;
		att.registeredAt = now;
		att.deadline = now + DESKTOP_SESSION_MS;
		ws.serializeAttachment(att);
		ws.send(JSON.stringify({ t: 'registered', ttl: DESKTOP_SESSION_MS / 1000 }));
		await this.scheduleAlarm(Math.min(att.deadline, now + BINDING_TTL_MS));
	}

	private async answer(ws: WebSocket, att: Attachment, msg: Record<string, unknown>): Promise<void> {
		const sid = b64decode(msg.sid);
		const sealed = b64decode(msg.sealed);
		if (sid?.length !== 16 || !sealed || sealed.length === 0 || sealed.length > MAX_SEALED_BYTES) {
			return this.fail(ws, 'bad_request');
		}
		const sidStr = b64encode(sid);
		const phone = this.ctx
			.getWebSockets('phone')
			.find((p) => (p.deserializeAttachment() as Attachment).sid === sidStr);
		// An answer for a phone that already left is dropped; nothing else is relayed.
		if (!phone) return;
		phone.send(JSON.stringify({ t: 'answer', sid: sidStr, sealed: b64encode(sealed), ip: att.ip }));
		phone.close(1000, 'done');
	}

	// --- phone -----------------------------------------------------------

	private async punch(ws: WebSocket, att: Attachment, msg: Record<string, unknown>): Promise<void> {
		const now = Date.now();
		if (!this.punches.take(now)) return this.fail(ws, 'rate_limited');
		const sid = b64decode(msg.sid);
		const proof = b64decode(msg.proof);
		const sealed = b64decode(msg.sealed);
		if (sid?.length !== 16 || proof?.length !== 32 || !sealed || sealed.length === 0 || sealed.length > MAX_SEALED_BYTES) {
			return this.fail(ws, 'bad_request');
		}

		// Not registered, desktop offline and wrong proof all look the same, so a
		// stranger learns nothing about whether the desktop exists or is online.
		const b = await this.loadBinding();
		const desktop = this.liveDesktop(now);
		const nonce = b64decode(att.nonce)!;
		const ok = b !== null && (await verifyHmac(b64decode(b.authKey)!, proof, punchInput(nonce, sid)));
		if (!ok || !desktop) return this.fail(ws, 'unavailable');

		const sidStr = b64encode(sid);
		if (this.ctx.getWebSockets('phone').some((p) => (p.deserializeAttachment() as Attachment).sid === sidStr)) {
			return this.fail(ws, 'bad_request');
		}
		att.sid = sidStr;
		ws.serializeAttachment(att);
		desktop.send(JSON.stringify({ t: 'offer', sid: sidStr, sealed: b64encode(sealed), ip: att.ip }));
	}

	// --- helpers ---------------------------------------------------------

	/** The registered desktop socket, if it has pinged recently. Closes a stale one. */
	private liveDesktop(now: number): WebSocket | null {
		for (const ws of this.ctx.getWebSockets('desktop')) {
			const att = ws.deserializeAttachment() as Attachment;
			if (!att.verified) continue;
			const ping = this.ctx.getWebSocketAutoResponseTimestamp(ws)?.getTime() ?? 0;
			if (now - Math.max(ping, att.registeredAt ?? 0) > DESKTOP_STALE_MS) {
				this.fail(ws, 'stale', 1000);
				continue;
			}
			return ws;
		}
		return null;
	}

	private afterClose(ws: WebSocket): void {
		const att = ws.deserializeAttachment() as Attachment | null;
		if (att?.role !== 'desktop' || !att.verified) return;
		if (this.ctx.getWebSockets('desktop').some((d) => d !== ws && (d.deserializeAttachment() as Attachment).verified)) return;
		// The desktop left: phones waiting on it get told now rather than timing out.
		for (const p of this.ctx.getWebSockets('phone')) {
			if ((p.deserializeAttachment() as Attachment).sid) this.fail(p, 'unavailable', 1000);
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
		const times: number[] = [];
		for (const ws of this.ctx.getWebSockets()) {
			if (ws.readyState === WebSocket.OPEN) times.push((ws.deserializeAttachment() as Attachment).deadline);
		}
		const b = await this.loadBinding();
		if (b) times.push(b.lastSeen + BINDING_TTL_MS);
		if (times.length) await this.ctx.storage.setAlarm(Math.max(Date.now() + 1000, Math.min(...times)));
	}
}
