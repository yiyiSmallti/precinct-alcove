// Dedicated APNs provider. The signing key never leaves this service.
const base64url = bytes => btoa(String.fromCharCode(...new Uint8Array(bytes))).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
const encode = text => new TextEncoder().encode(text)
const part = value => base64url(encode(JSON.stringify(value)))
let cached
async function providerToken(env) {
  const iat = Math.floor(Date.now() / 1000)
  if (cached?.kid === env.KEY_ID && cached.team === env.TEAM_ID && cached.until > iat) return cached.jwt
  const key = Uint8Array.from(atob(env.APNS_KEY.replace(/-----[^-]+-----|\s/g, '')), c => c.charCodeAt(0))
  const signer = await crypto.subtle.importKey('pkcs8', key, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign'])
  const input = part({ alg: 'ES256', kid: env.KEY_ID }) + '.' + part({ iss: env.TEAM_ID, iat })
  const sig = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, signer, encode(input))
  const jwt = input + '.' + base64url(sig)
  cached = { jwt, kid: env.KEY_ID, team: env.TEAM_ID, until: iat + 2700 }
  return jwt
}

export default {
  async fetch(req, env) {
    if (req.method !== 'POST' || new URL(req.url).pathname !== '/push') return new Response(null, { status: 404 })
    if (!env.PUSH_SECRET || req.headers.get('authorization') !== 'Bearer ' + env.PUSH_SECRET) return new Response(null, { status: 403 })
    const p = await req.json().catch(() => null)
    if (typeof p?.token !== 'string' || !/^(?:[a-f0-9]{2}){16,128}$/.test(p.token) ||
        typeof p.message !== 'string' || !p.message.length || p.message.length > 100) return new Response(null, { status: 400 })
    const host = env.SANDBOX === 'true' ? 'api.sandbox.push.apple.com' : 'api.push.apple.com'
    const response = await fetch('https://' + host + '/3/device/' + p.token, {
      method: 'POST', redirect: 'manual',
      headers: {
        authorization: 'bearer ' + await providerToken(env),
        'apns-topic': 'com.precinct.alcove.mobile', 'apns-push-type': 'alert',
        'apns-expiration': String(Math.floor(Date.now() / 1000) + 600),
        'content-type': 'application/json'
      },
      body: JSON.stringify({ aps: { alert: { title: 'AlcoveGO', body: p.message }, sound: 'default' } })
    })
    if (response.status >= 300 && response.status < 400) return new Response(null, { status: 502 })
    const headers = {}
    if (!response.ok) {
      const error = await response.json().catch(() => null)
      if (/^[A-Za-z]{1,64}$/.test(error?.reason ?? '')) headers['x-apns-reason'] = error.reason
    }
    return new Response(null, { status: response.status, headers })
  }
}
