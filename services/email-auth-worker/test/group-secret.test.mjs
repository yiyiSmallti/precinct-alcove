import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import worker, { groupFetchPayload, groupGrantPayload, groupSecretFor, parseGroupKey } from '../src/index.mjs';

const ISSUER = 'https://auth.precinct.cloud';

// services/signal/PROTOCOL.md §8.1 and §12; computed independently with Node's crypto.
const V = {
	email: 'alice@example.com',
	accountKey: 'c94df9353fbd43fde56cef52e921bf56eecccf20996d8f7f8ce8a03db045c9ef',
	groupKey: 'k1:ERERERERERERERERERERERERERERERERERERERERERE=',
	S: '46c4f2cfdbcffc78d2a6602485ac4384265b1e6547adeae53c6c4e10ea476d0a',
};

const hex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
const b64 = (b) => btoa(String.fromCharCode(...b));
const unb64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
const enc = (s) => new TextEncoder().encode(s);

async function ed25519() {
	const k = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
	const pkcs8 = new Uint8Array(await crypto.subtle.exportKey('pkcs8', k.privateKey));
	const raw = new Uint8Array(await crypto.subtle.exportKey('raw', k.publicKey));
	return { priv: k.privateKey, pkcs8: b64(pkcs8), pub: b64(raw) };
}

const issuerKey = await ed25519();

function envWith(extra = {}) {
	return {
		OTP_KV: env.OTP_KV,
		ISSUER,
		SIGNING_PRIVATE_KEY_PKCS8_B64: issuerKey.pkcs8,
		SIGNING_PUBLIC_KEY_B64: issuerKey.pub,
		GROUP_KEY: V.groupKey,
		...extra,
	};
}

async function call(path, body, e) {
	const res = await worker.fetch(
		new Request(`${ISSUER}${path}`, { method: 'POST', body: JSON.stringify(body), headers: { 'content-type': 'application/json' } }),
		e,
	);
	return { status: res.status, body: await res.json() };
}

/** Completes an email OTP for a fresh device, seeding the code straight into KV. */
async function verify(e, email = V.email) {
	const device = await ed25519();
	const code = '123456';
	const hash = hex(new Uint8Array(await crypto.subtle.digest('SHA-256', enc(`${email}|${code}`))));
	await env.OTP_KV.put(`otp:${email}`, JSON.stringify({ hash, attempts: 0 }));
	const deviceId = hex(crypto.getRandomValues(new Uint8Array(16)));
	const r = await call('/v1/email/verify', { email, code, deviceId, devicePubKey: device.pub }, e);
	return { ...r, device, deviceId };
}

async function verifySig(pubB64, sigB64, payload) {
	const key = await crypto.subtle.importKey('raw', unb64(pubB64), { name: 'Ed25519' }, false, ['verify']);
	return crypto.subtle.verify('Ed25519', key, unb64(sigB64), enc(payload));
}

async function fetchSecrets(e, v, { ts = Math.floor(Date.now() / 1000), attestation = v.body.attestation, signer = v.device.priv } = {}) {
	const sig = await crypto.subtle.sign('Ed25519', signer, enc(groupFetchPayload(ISSUER, attestation.deviceId, ts)));
	return call('/v1/email/group-secret', { attestation, ts, signature: b64(new Uint8Array(sig)) }, e);
}

describe('derivation', () => {
	it('matches the spec vector', async () => {
		const k = parseGroupKey(V.groupKey);
		expect(k.kid).toBe('k1');
		expect(hex(await groupSecretFor(k.key, k.kid, V.accountKey))).toBe(V.S);
	});

	it('refuses malformed keys', () => {
		for (const bad of [undefined, '', 'k1', ':AAAA', 'K1:' + 'A'.repeat(44), 'k1:' + b64(new Uint8Array(16)), 'k1:not base64!', 'way-too-long-kid-x:' + b64(new Uint8Array(32))]) {
			expect(parseGroupKey(bad)).toBeNull();
		}
	});
});

describe('verify issues a group secret', () => {
	it('returns the attestation plus a device-bound group secret', async () => {
		const v = await verify(envWith());
		expect(v.status).toBe(200);
		expect(v.body.accountKey).toBe(V.accountKey);
		expect(v.body.attestation.deviceId).toBe(v.deviceId);
		const [g] = v.body.groupSecrets;
		expect(v.body.groupSecrets).toHaveLength(1);
		expect(g.kid).toBe('k1');
		expect(hex(unb64(g.secret))).toBe(V.S);
		const secretHash = hex(new Uint8Array(await crypto.subtle.digest('SHA-256', unb64(g.secret))));
		const payload = groupGrantPayload({ issuer: ISSUER, accountKey: V.accountKey, deviceId: v.deviceId, devicePubKey: v.device.pub, kid: 'k1', secretHash, issuedAt: g.issuedAt });
		expect(await verifySig(issuerKey.pub, g.signature, payload)).toBe(true);
	});

	it('gives every device of the account the same secret, and other accounts a different one', async () => {
		const a = await verify(envWith());
		const b = await verify(envWith());
		const other = await verify(envWith(), 'bob@example.com');
		expect(a.body.groupSecrets[0].secret).toBe(b.body.groupSecrets[0].secret);
		expect(other.body.groupSecrets[0].secret).not.toBe(a.body.groupSecrets[0].secret);
	});

	it('fails closed: no key, no secret, but login still works', async () => {
		for (const GROUP_KEY of [undefined, '', 'k1:short']) {
			const v = await verify(envWith({ GROUP_KEY, GROUP_KEY_PREVIOUS: V.groupKey }));
			expect(v.status).toBe(200);
			expect(v.body.attestation).toBeTruthy();
			expect(v.body.groupSecrets).toBeUndefined();
		}
	});

	it('issues the previous key too while it is being rotated out', async () => {
		const v = await verify(envWith({ GROUP_KEY: 'k2:' + b64(new Uint8Array(32).fill(0x22)), GROUP_KEY_PREVIOUS: V.groupKey }));
		expect(v.body.groupSecrets.map((g) => g.kid)).toEqual(['k2', 'k1']);
		expect(hex(unb64(v.body.groupSecrets[1].secret))).toBe(V.S);
		expect(v.body.groupSecrets[0].secret).not.toBe(v.body.groupSecrets[1].secret);
	});
});

describe('group-secret endpoint (existing attestation, no new code)', () => {
	it('hands the secret to the device the attestation names', async () => {
		const v = await verify(envWith({ GROUP_KEY: undefined }));
		expect(v.body.groupSecrets).toBeUndefined(); // bound before the key existed
		const r = await fetchSecrets(envWith(), v);
		expect(r.status).toBe(200);
		expect(r.body.accountKey).toBe(V.accountKey);
		expect(hex(unb64(r.body.groupSecrets[0].secret))).toBe(V.S);
	});

	it('refuses another key, a stale timestamp, a tampered or expired attestation', async () => {
		const v = await verify(envWith());
		const e = envWith();
		const stranger = await ed25519();
		expect((await fetchSecrets(e, v, { signer: stranger.priv })).status).toBe(401);
		expect((await fetchSecrets(e, v, { ts: Math.floor(Date.now() / 1000) - 600 })).status).toBe(401);
		expect((await fetchSecrets(e, v, { attestation: { ...v.body.attestation, email: 'bob@example.com' } })).status).toBe(401);
		expect((await fetchSecrets(e, v, { attestation: { ...v.body.attestation, devicePubKey: stranger.pub } })).status).toBe(401);
		expect((await fetchSecrets(e, v, { attestation: { ...v.body.attestation, expiresAt: 1 } })).status).toBe(401);
		// Signed by another issuer key entirely.
		const otherIssuer = await ed25519();
		expect((await fetchSecrets(envWith({ SIGNING_PUBLIC_KEY_B64: otherIssuer.pub }), v)).status).toBe(401);
	});

	it('is closed when no group key is configured', async () => {
		const v = await verify(envWith());
		expect((await fetchSecrets(envWith({ GROUP_KEY: undefined }), v)).status).toBe(503);
	});

	it('rejects malformed requests', async () => {
		expect((await call('/v1/email/group-secret', { ts: 1 }, envWith())).status).toBe(400);
	});
});
