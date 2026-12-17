// Alcove email and federated account issuer (auth.precinct.cloud).
import { verifyProvider } from './federated.mjs';

// Optional OIDC_USERINFO maps approved issuers to HTTPS UserInfo endpoints.
// WECOM_CORP_SECRETS is a Worker secret mapping CorpID to its app secret.
//
// Required secrets (`wrangler secret put ...`):
//   - SIGNING_PRIVATE_KEY_PKCS8_B64 : base64 PKCS#8 Ed25519 private key
//   - SIGNING_PUBLIC_KEY_B64        : base64 raw 32-byte Ed25519 public key
//   - RESEND_API_KEY                : Resend API key (or set BREVO_API_KEY)
//   - GROUP_KEY                     : "<kid>:<base64 key of at least 32 bytes>", the
//                                     key behind email account group secrets
//                                     (services/signal/PROTOCOL.md §8.1). Without it
//                                     no group secret is issued; login still works.
//   - GROUP_KEY_PREVIOUS            : optional, same format, the key being rotated
//                                     out; its secret is issued too during the overlap
//
// Optional vars (in wrangler.jsonc):
//   - ISSUER                        : default "https://auth.precinct.cloud"
//   - EMAIL_FROM                    : default "Alcove <noreply@precinct.cloud>"
//   - ATTESTATION_TTL_SECONDS       : default "2592000" (30 days)

const OTP_TTL_SECONDS = 600;
const SEND_COOLDOWN_SECONDS = 55;
const MAX_VERIFY_ATTEMPTS = 5;
// How far a group-secret request's timestamp may be from the server clock.
const GROUP_FETCH_SKEW_SECONDS = 300;
const KID_RE = /^[a-z0-9-]{1,16}$/;

function json(data, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'no-store',
    },
  });
}

function normalizeEmail(raw) {
  return String(raw || '').trim().toLowerCase();
}

function isValidEmail(email) {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email) && email.length <= 254;
}

function bytesToHex(buf) {
  return Array.from(new Uint8Array(buf), (b) => b.toString(16).padStart(2, '0')).join('');
}

function b64ToBytes(b64) {
  const bin = atob(b64.trim());
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function bytesToB64(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin);
}

async function sha256Hex(str) {
  const data = new TextEncoder().encode(str);
  const hash = await crypto.subtle.digest('SHA-256', data);
  return bytesToHex(hash);
}

// Matches Go auth.AccountKeyFor.
async function accountKeyFor(provider, issuer, subject) {
  const cleanIssuer = issuer.trim().replace(/\/+$/, '');
  const fields = [provider, cleanIssuer, subject];
  if (!fields.some((f) => f.includes('|'))) {
    return sha256Hex(`alcove-account-v1:${fields.join('|')}`);
  }
  const prefixed = fields.map((f) => `${new TextEncoder().encode(f).length}:${f}`).join('');
  return sha256Hex(`alcove-account-v2:${prefixed}`);
}

function generateCode() {
  const arr = new Uint32Array(1);
  crypto.getRandomValues(arr);
  return String(arr[0] % 1000000).padStart(6, '0');
}

async function sendEmailCode(env, email, code) {
  const from = env.EMAIL_FROM || 'Alcove <noreply@precinct.cloud>';
  const subject = `Alcove 登录验证码：${code}`;
  const text = `你的 Alcove 登录验证码是：${code}\n\n10 分钟内有效。如非本人操作请忽略此邮件。`;

  if (env.RESEND_API_KEY) {
    const resp = await fetch('https://api.resend.com/emails', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${env.RESEND_API_KEY}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({ from, to: [email], subject, text }),
    });
    if (!resp.ok) {
      const msg = await resp.text();
      throw new Error(`Resend HTTP ${resp.status}: ${msg.slice(0, 200)}`);
    }
    return;
  }

  if (env.BREVO_API_KEY) {
    const m = from.match(/^(.*)<([^>]+)>$/);
    const sender = m ? { name: m[1].trim(), email: m[2].trim() } : { email: from };
    const resp = await fetch('https://api.brevo.com/v3/smtp/email', {
      method: 'POST',
      headers: {
        'api-key': env.BREVO_API_KEY,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        sender,
        to: [{ email }],
        subject,
        textContent: text,
      }),
    });
    if (!resp.ok) {
      const msg = await resp.text();
      throw new Error(`Brevo HTTP ${resp.status}: ${msg.slice(0, 200)}`);
    }
    return;
  }

  throw new Error('未配置发信密钥（请设置 RESEND_API_KEY 或 BREVO_API_KEY）');
}

function attestationPayload(att) {
  if (att.federated === true) {
    return ['alcove-account-attest-v1', att.issuer, att.accountKey, att.deviceId, att.devicePubKey, att.issuedAt, att.expiresAt].join('|');
  }
  return `alcove-email-attest-v1|${att.issuer}|${att.email}|${att.accountKey}|${att.deviceId}|${att.devicePubKey}|${att.issuedAt}|${att.expiresAt}`;
}

async function signPayload(env, payload) {
  const pkcs8 = b64ToBytes(env.SIGNING_PRIVATE_KEY_PKCS8_B64);
  const key = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, false, ['sign']);
  const sig = await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(payload));
  return bytesToB64(new Uint8Array(sig));
}

async function signAttestation(env, att) {
  return signPayload(env, attestationPayload(att));
}

async function verifyEd25519(pubB64, sigB64, payload) {
  try {
    const pub = b64ToBytes(pubB64);
    const sig = b64ToBytes(sigB64);
    if (pub.length !== 32 || sig.length !== 64) return false;
    const key = await crypto.subtle.importKey('raw', pub, { name: 'Ed25519' }, false, ['verify']);
    return await crypto.subtle.verify('Ed25519', key, sig, new TextEncoder().encode(payload));
  } catch {
    return false;
  }
}

// --- email account group secrets (services/signal/PROTOCOL.md §8.1) -------

// Parses "<kid>:<base64>"; anything else (missing, short, malformed) is null,
// and a null key means no group secret is issued: fail closed.
export function parseGroupKey(raw) {
  if (typeof raw !== 'string') return null;
  const i = raw.indexOf(':');
  if (i < 0) return null;
  const kid = raw.slice(0, i).trim();
  if (!KID_RE.test(kid)) return null;
  let key;
  try {
    key = b64ToBytes(raw.slice(i + 1));
  } catch {
    return null;
  }
  if (key.length < 32) return null;
  return { kid, key };
}

// S = HMAC-SHA256(K, "alcove-email-group/1" 0x00 kid 0x00 accountKey)
export async function groupSecretFor(key, kid, accountKey) {
  const k = await crypto.subtle.importKey('raw', key, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const msg = new TextEncoder().encode(`alcove-email-group/1\0${kid}\0${accountKey}`);
  return new Uint8Array(await crypto.subtle.sign('HMAC', k, msg));
}

export function groupGrantPayload(g) {
  return `alcove-email-group-v1|${g.issuer}|${g.accountKey}|${g.deviceId}|${g.devicePubKey}|${g.kid}|${g.secretHash}|${g.issuedAt}`;
}

// The group secrets for accountKey, current key first, each with an issuer
// signature binding it to this device like the attestation is. Empty when
// GROUP_KEY is not configured.
async function issueGroupSecrets(env, issuer, accountKey, deviceId, devicePubKey, now) {
  const keys = [parseGroupKey(env.GROUP_KEY)];
  if (keys[0]) keys.push(parseGroupKey(env.GROUP_KEY_PREVIOUS));
  const out = [];
  for (const k of keys) {
    if (!k || out.some((o) => o.kid === k.kid)) continue;
    const secret = await groupSecretFor(k.key, k.kid, accountKey);
    const grant = { issuer, accountKey, deviceId, devicePubKey, kid: k.kid, secretHash: bytesToHex(await crypto.subtle.digest('SHA-256', secret)), issuedAt: now };
    out.push({ kid: k.kid, secret: bytesToB64(secret), issuedAt: now, signature: await signPayload(env, groupGrantPayload(grant)) });
  }
  return out;
}

export function groupFetchPayload(issuer, deviceId, ts) {
  return `alcove-email-group-fetch-v1|${issuer}|${deviceId}|${ts}`;
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const issuer = (env.ISSUER || url.origin).replace(/\/+$/, '');

    if (request.method === 'GET' && url.pathname === '/.well-known/alcove-auth.json') {
      if (!env.SIGNING_PUBLIC_KEY_B64) {
        return json({ error: 'issuer key not configured' }, 503);
      }
      return json({
        issuer,
        publicKey: env.SIGNING_PUBLIC_KEY_B64.trim(),
      });
    }

    if (request.method === 'POST' && url.pathname === '/v1/account/verify') {
      if (!parseGroupKey(env.GROUP_KEY) || !env.SIGNING_PRIVATE_KEY_PKCS8_B64) {
        return json({error:'account service unavailable'}, 503);
      }
      let body;
      try {
        body = await request.json();
        if (typeof body.deviceId !== 'string' || !/^[a-zA-Z0-9_.-]{1,128}$/.test(body.deviceId) ||
            b64ToBytes(body.devicePubKey).length !== 32 || bytesToB64(b64ToBytes(body.devicePubKey)) !== body.devicePubKey) {
          return json({error:'invalid device'},400);
        }
      } catch { return json({error:'invalid request'},400); }
      let user;
      try { user = await verifyProvider(env, body); }
      catch { return json({error:'provider verification failed'},401); }
      if (!user) return json({error:'provider verification failed'},401);
      const {deviceId,devicePubKey} = body;
      const accountKey = await accountKeyFor(user.provider,user.issuer,user.subject);
      const now = Math.floor(Date.now()/1000);
      const ttl = Math.max(3600,parseInt(env.ATTESTATION_TTL_SECONDS || '2592000',10) || 2592000);
      const attestation = {federated:true,issuer,accountKey,deviceId,devicePubKey,issuedAt:now,expiresAt:now+ttl};
      attestation.signature = await signAttestation(env,attestation);
      const groupSecrets = await issueGroupSecrets(env,issuer,accountKey,deviceId,devicePubKey,now);
      return json({user,accountKey,attestation,groupSecrets});
    }

    if (request.method === 'POST' && url.pathname === '/v1/email/start') {
      let body;
      try {
        body = await request.json();
      } catch {
        return json({ error: '无效的 JSON 请求' }, 400);
      }
      const email = normalizeEmail(body.email);
      if (!isValidEmail(email)) {
        return json({ error: '请输入有效的邮箱地址' }, 400);
      }
      const cooldownKey = `cd:${email}`;
      if (await env.OTP_KV.get(cooldownKey)) {
        return json({ error: '发送过于频繁，请稍后再试' }, 429);
      }
      const code = generateCode();
      const codeHash = await sha256Hex(`${email}|${code}`);
      await env.OTP_KV.put(
        `otp:${email}`,
        JSON.stringify({ hash: codeHash, attempts: 0 }),
        { expirationTtl: OTP_TTL_SECONDS },
      );
      await env.OTP_KV.put(cooldownKey, '1', { expirationTtl: SEND_COOLDOWN_SECONDS });

      try {
        await sendEmailCode(env, email, code);
      } catch (err) {
        await env.OTP_KV.delete(`otp:${email}`);
        await env.OTP_KV.delete(cooldownKey);
        return json({ error: `发送邮件失败：${err.message}` }, 502);
      }
      return json({ ok: true, expiresIn: OTP_TTL_SECONDS });
    }

    if (request.method === 'POST' && url.pathname === '/v1/email/verify') {
      let body;
      try {
        body = await request.json();
      } catch {
        return json({ error: '无效的 JSON 请求' }, 400);
      }
      const email = normalizeEmail(body.email);
      const code = String(body.code || '').trim();
      const deviceId = String(body.deviceId || '').trim();
      const devicePubKey = String(body.devicePubKey || '').trim();
      if (!isValidEmail(email) || !/^\d{6}$/.test(code) || !deviceId || !devicePubKey) {
        return json({ error: '邮箱、验证码或设备标识无效' }, 400);
      }
      if (b64ToBytes(devicePubKey).length !== 32) {
        return json({ error: '设备公钥长度无效' }, 400);
      }

      const otpKey = `otp:${email}`;
      const raw = await env.OTP_KV.get(otpKey);
      if (!raw) {
        return json({ error: '验证码不存在或已过期，请重新获取' }, 400);
      }
      const rec = JSON.parse(raw);
      const gotHash = await sha256Hex(`${email}|${code}`);
      if (gotHash !== rec.hash) {
        const attempts = (rec.attempts || 0) + 1;
        if (attempts >= MAX_VERIFY_ATTEMPTS) {
          await env.OTP_KV.delete(otpKey);
          return json({ error: '验证码错误次数过多，请重新获取' }, 400);
        }
        await env.OTP_KV.put(otpKey, JSON.stringify({ hash: rec.hash, attempts }), { expirationTtl: OTP_TTL_SECONDS });
        return json({ error: '验证码错误' }, 400);
      }
      await env.OTP_KV.delete(otpKey);

      const now = Math.floor(Date.now() / 1000);
      const ttl = Math.max(3600, parseInt(env.ATTESTATION_TTL_SECONDS || '2592000', 10) || 2592000);
      const accountKey = await accountKeyFor('email', issuer, email);
      const attestation = {
        issuer,
        email,
        accountKey,
        deviceId,
        devicePubKey,
        issuedAt: now,
        expiresAt: now + ttl,
      };
      attestation.signature = await signAttestation(env, attestation);
      const groupSecrets = await issueGroupSecrets(env, issuer, accountKey, deviceId, devicePubKey, now);

      const out = { issuer, email, accountKey, attestation };
      // Older clients ignore the extra field.
      if (groupSecrets.length) out.groupSecrets = groupSecrets;
      return json(out);
    }

    // A device that already holds an attestation from this issuer gets (or
    // refreshes, after a key rotation) its account's group secrets without a
    // new code: it shows the attestation and signs a fresh timestamp with the
    // device key the attestation names.
    if (request.method === 'POST' && ['/v1/email/group-secret', '/v1/account/group-secret'].includes(url.pathname)) {
      if (!parseGroupKey(env.GROUP_KEY)) {
        return json({ error: 'group secrets not configured' }, 503);
      }
      let body;
      try {
        body = await request.json();
      } catch {
        return json({ error: '无效的 JSON 请求' }, 400);
      }
      const att = body && body.attestation;
      const ts = Number(body && body.ts);
      if (!att || typeof att !== 'object' || !Number.isInteger(ts) || typeof body.signature !== 'string') {
        return json({ error: 'bad request' }, 400);
      }
      const now = Math.floor(Date.now() / 1000);
      const deny = () => json({ error: 'unauthorized' }, 401);
      if (Math.abs(now - ts) > GROUP_FETCH_SKEW_SECONDS) return deny();
      const federated = url.pathname === '/v1/account/group-secret';
      if ((att.federated === true) !== federated) return deny();
      const fields = ['issuer', 'accountKey', 'deviceId', 'devicePubKey', 'signature'];
      if (!federated) fields.push('email');
      if (fields.some((f) => typeof att[f] !== 'string') || !Number.isInteger(att.issuedAt) || !Number.isInteger(att.expiresAt)) return deny();
      if (att.issuer.replace(/\/+$/, '') !== issuer || att.expiresAt <= now) return deny();
      if (!env.SIGNING_PUBLIC_KEY_B64 || !(await verifyEd25519(env.SIGNING_PUBLIC_KEY_B64, att.signature, attestationPayload(att)))) return deny();
      if (!federated && att.accountKey !== (await accountKeyFor('email', issuer, normalizeEmail(att.email)))) return deny();
      if (!(await verifyEd25519(att.devicePubKey, body.signature, groupFetchPayload(issuer, att.deviceId, ts)))) return deny();

      const groupSecrets = await issueGroupSecrets(env, issuer, att.accountKey, att.deviceId, att.devicePubKey, now);
      return json({ issuer, accountKey: att.accountKey, groupSecrets });
    }

    return json({ error: 'not found' }, 404);
  },
};
