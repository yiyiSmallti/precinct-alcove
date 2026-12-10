// Alcove signal service: helps a phone and a desktop swap addresses so they can
// connect to each other directly over UDP, and, when that fails, pipes their
// end-to-end encrypted stream between them (relay mode). It also lists an
// account's registered desktops to that account's other devices (groups).
// Protocol: PROTOCOL.md next to this directory.

import { GID_RE, RID_RE, SID_HEX_RE, TOKEN_HEX_RE, ipKey } from './protocol';

const ROLES: Record<string, 'desktop' | 'phone' | 'relay' | 'group'> = {
	'/v1/desktop': 'desktop',
	'/v1/phone': 'phone',
	'/v1/relay': 'relay',
	'/v1/group': 'group',
};

export { Group } from './group';
export { Rendezvous } from './rendezvous';

export default {
	async fetch(req: Request, env: Env): Promise<Response> {
		const url = new URL(req.url);
		const role = ROLES[url.pathname] ?? null;
		if (!role) return new Response('not found', { status: 404 });
		if (req.method !== 'GET' || req.headers.get('Upgrade')?.toLowerCase() !== 'websocket') {
			return new Response('expected a WebSocket upgrade', { status: 426 });
		}
		if (role === 'group') {
			const gid = url.searchParams.get('gid') ?? '';
			if (!GID_RE.test(gid)) return new Response('bad gid', { status: 400 });
			const ip = req.headers.get('CF-Connecting-IP') ?? '';
			const { success } = await env.IP_LIMIT.limit({ key: `group:${ipKey(ip)}` });
			if (!success) return new Response('rate limited', { status: 429 });
			const stub = env.GROUP.get(env.GROUP.idFromName(gid));
			return stub.fetch(new Request(url.toString(), { headers: { Upgrade: 'websocket', 'x-alcove-ip': ip } }));
		}
		const rid = url.searchParams.get('rid') ?? '';
		if (!RID_RE.test(rid)) return new Response('bad rid', { status: 400 });
		const sid = url.searchParams.get('sid') ?? '';
		const token = url.searchParams.get('token') ?? '';
		if (role === 'relay' && (!SID_HEX_RE.test(sid) || !TOKEN_HEX_RE.test(token))) {
			return new Response('bad relay session', { status: 400 });
		}

		const ip = req.headers.get('CF-Connecting-IP') ?? '';
		const { success } = await env.IP_LIMIT.limit({ key: `${role}:${ipKey(ip)}` });
		if (!success) return new Response('rate limited', { status: 429 });

		const headers = new Headers({
			Upgrade: 'websocket',
			'x-alcove-role': role,
			'x-alcove-rid': rid,
			'x-alcove-ip': ip,
		});
		if (role === 'relay') {
			headers.set('x-alcove-sid', sid);
			headers.set('x-alcove-token', token);
		}
		const stub = env.RENDEZVOUS.get(env.RENDEZVOUS.idFromName(rid));
		return stub.fetch(new Request(url.toString(), { headers }));
	},
} satisfies ExportedHandler<Env>;
