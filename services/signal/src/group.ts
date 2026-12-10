// One Durable Object per account group id (gid). It lists the desktops of one
// Alcove account that are registered right now, as sealed cards only members
// of the account can open (PROTOCOL.md §8). It is a directory, not a trust
// anchor: whoever finds a desktop here still has to pass that desktop's own
// alcove-e2ee/1 handshake and account proof.
//
// Membership is driven by the desktops' Rendezvous objects: they call join()
// when a registered desktop sends `group`, and leave() when it goes away. When
// the last member leaves, the object deletes everything it stored.

import { DurableObject } from 'cloudflare:workers';
import {
	LIST_DEADLINE_MS,
	LIST_LIMIT,
	MAX_FRAME_BYTES,
	MAX_GROUP_MEMBERS,
	PROTOCOL_VERSION,
	Window,
	b64decode,
	b64encode,
	equalBytes,
	listInput,
	verifyHmac,
} from './protocol';

interface Member {
	card: string; // base64, sealed by the members
	token: string; // which registration of the rid put it here
	expires: number;
}

export type JoinResult = 'ok' | 'conflict' | 'full';

export class Group extends DurableObject<Env> {
	// In memory only, like the Rendezvous windows (see the note there).
	private lists = new Window(LIST_LIMIT.max, LIST_LIMIT.windowMs);

	/** Adds or refreshes rid's card. The first member fixes the group key. */
	async join(rid: string, token: string, groupKey: string, card: string, expires: number): Promise<JoinResult> {
		const now = Date.now();
		await this.prune(now);
		const key = await this.ctx.storage.get<string>('key');
		if (key !== undefined && !equalBytes(b64decode(key)!, b64decode(groupKey)!)) return 'conflict';
		const members = await this.ctx.storage.list<Member>({ prefix: 'm:' });
		if (!members.has(`m:${rid}`) && members.size >= MAX_GROUP_MEMBERS) return 'full';
		if (key === undefined) await this.ctx.storage.put('key', groupKey);
		await this.ctx.storage.put(`m:${rid}`, { card, token, expires } satisfies Member);
		await this.schedule();
		return 'ok';
	}

	/** Removes rid if it is still the registration identified by token. */
	async leave(rid: string, token: string): Promise<void> {
		const m = await this.ctx.storage.get<Member>(`m:${rid}`);
		if (m?.token !== token) return;
		await this.ctx.storage.delete(`m:${rid}`);
		await this.forgetIfEmpty();
	}

	async alarm(): Promise<void> {
		await this.prune(Date.now());
		await this.schedule();
	}

	/** GET /v1/group: hello → list → members, then close. */
	async fetch(req: Request): Promise<Response> {
		const ip = req.headers.get('x-alcove-ip') ?? '';
		const { 0: client, 1: server } = new WebSocketPair();
		server.accept();
		const nonce = crypto.getRandomValues(new Uint8Array(32));
		const fail = (code: string, closeCode = 1008) => {
			try {
				server.send(JSON.stringify({ t: 'error', code }));
				server.close(closeCode, code);
			} catch {
				// already closed
			}
		};
		const timer = setTimeout(() => fail('timeout', 1000), LIST_DEADLINE_MS);
		let done = false;
		server.addEventListener('message', async (e) => {
			if (done) return fail('bad_request');
			done = true;
			clearTimeout(timer);
			if (typeof e.data !== 'string') return fail('bad_request');
			if (new TextEncoder().encode(e.data).length > MAX_FRAME_BYTES) return fail('too_large', 1009);
			let msg: Record<string, unknown>;
			try {
				msg = JSON.parse(e.data);
			} catch {
				return fail('bad_request');
			}
			if (!msg || typeof msg !== 'object' || msg.t !== 'list') return fail('bad_request');
			const proof = b64decode(msg.proof);
			if (proof?.length !== 32) return fail('bad_request');
			if (!this.lists.take(Date.now())) return fail('rate_limited');

			// An empty or unknown group and a wrong proof look the same.
			await this.prune(Date.now());
			const key = await this.ctx.storage.get<string>('key');
			if (key === undefined || !(await verifyHmac(b64decode(key)!, proof, listInput(nonce)))) return fail('unavailable');
			const members = [...(await this.ctx.storage.list<Member>({ prefix: 'm:' }))].map(([k, m]) => ({ rid: k.slice(2), card: m.card }));
			server.send(JSON.stringify({ t: 'members', members }));
			server.close(1000, 'done');
		});
		server.addEventListener('close', () => clearTimeout(timer));
		server.send(JSON.stringify({ t: 'hello', v: PROTOCOL_VERSION, nonce: b64encode(nonce), ip }));
		return new Response(null, { status: 101, webSocket: client });
	}

	private async prune(now: number): Promise<void> {
		const members = await this.ctx.storage.list<Member>({ prefix: 'm:' });
		const gone = [...members].filter(([, m]) => m.expires <= now).map(([k]) => k);
		if (gone.length) await this.ctx.storage.delete(gone);
		await this.forgetIfEmpty();
	}

	private async forgetIfEmpty(): Promise<void> {
		if ((await this.ctx.storage.list({ prefix: 'm:', limit: 1 })).size === 0) {
			await this.ctx.storage.deleteAlarm();
			await this.ctx.storage.deleteAll();
		}
	}

	private async schedule(): Promise<void> {
		const members = await this.ctx.storage.list<Member>({ prefix: 'm:' });
		if (members.size === 0) return;
		await this.ctx.storage.setAlarm(Math.min(...[...members.values()].map((m) => m.expires)));
	}
}
