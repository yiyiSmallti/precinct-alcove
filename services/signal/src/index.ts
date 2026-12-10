// Alcove signal service: helps a phone and a desktop swap addresses so they can
// connect to each other directly over UDP. It never carries connection data.
// Protocol: PROTOCOL.md next to this directory.

import { RID_RE, ipKey } from './protocol';

export { Rendezvous } from './rendezvous';

export default {
	async fetch(req: Request, env: Env): Promise<Response> {
		const url = new URL(req.url);
		const role = url.pathname === '/v1/desktop' ? 'desktop' : url.pathname === '/v1/phone' ? 'phone' : null;
		if (!role) return new Response('not found', { status: 404 });
		if (req.method !== 'GET' || req.headers.get('Upgrade')?.toLowerCase() !== 'websocket') {
			return new Response('expected a WebSocket upgrade', { status: 426 });
		}
		const rid = url.searchParams.get('rid') ?? '';
		if (!RID_RE.test(rid)) return new Response('bad rid', { status: 400 });

		const ip = req.headers.get('CF-Connecting-IP') ?? '';
		const { success } = await env.IP_LIMIT.limit({ key: `${role}:${ipKey(ip)}` });
		if (!success) return new Response('rate limited', { status: 429 });

		const headers = new Headers({
			Upgrade: 'websocket',
			'x-alcove-role': role,
			'x-alcove-rid': rid,
			'x-alcove-ip': ip,
		});
		const stub = env.RENDEZVOUS.get(env.RENDEZVOUS.idFromName(rid));
		return stub.fetch(new Request(url.toString(), { headers }));
	},
} satisfies ExportedHandler<Env>;
