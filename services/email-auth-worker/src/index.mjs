// Cloudflare Worker for Alcove email OTP authentication (auth.precinct.cloud).
//
// Required secrets (`wrangler secret put ...`):
//   - SIGNING_PRIVATE_KEY_PKCS8_B64 : base64 PKCS#8 Ed25519 private key
//   - SIGNING_PUBLIC_KEY_B64        : base64 raw 32-byte Ed25519 public key
//   - RESEND_API_KEY                : Resend API key (or set BREVO_API_KEY)
//
// Optional vars (in wrangler.jsonc):
//   - ISSUER                        : default "https://auth.precinct.cloud"
//   - EMAIL_FROM                    : default "Alcove <noreply@precinct.cloud>"
//   - ATTESTATION_TTL_SECONDS       : default "2592000" (30 days)

const OTP_TTL_SECONDS = 600;
const SEND_COOLDOWN_SECONDS = 55;
const MAX_VERIFY_ATTEMPTS = 5;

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

// Matches Go auth.AccountKeyFor("email", issuer, email).
async function accountKeyForEmail(issuer, email) {
  const cleanIssuer = issuer.trim().replace(/\/+$/, '');
  const fields = ['email', cleanIssuer, email];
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

async function signAttestation(env, att) {
  const pkcs8 = b64ToBytes(env.SIGNING_PRIVATE_KEY_PKCS8_B64);
  const key = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, false, ['sign']);
  const payload = `alcove-email-attest-v1|${att.issuer}|${att.email}|${att.accountKey}|${att.deviceId}|${att.devicePubKey}|${att.issuedAt}|${att.expiresAt}`;
  const sig = await crypto.subtle.sign('Ed25519', key, new TextEncoder().encode(payload));
  return bytesToB64(new Uint8Array(sig));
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
      const accountKey = await accountKeyForEmail(issuer, email);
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

      return json({
        issuer,
        email,
        accountKey,
        attestation,
      });
    }

    return json({ error: 'not found' }, 404);
  },
};
