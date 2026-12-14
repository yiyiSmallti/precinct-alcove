import test from 'node:test'
import assert from 'node:assert/strict'
import worker from './worker.mjs'

test('authenticated APNs alert with a temporary signing key', async t => {
  const keys = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify'])
  const env = { PUSH_SECRET: 'fixture', KEY_ID: 'test', TEAM_ID: 'test', SANDBOX: 'true',
    APNS_KEY: Buffer.from(await crypto.subtle.exportKey('pkcs8', keys.privateKey)).toString('base64') }
  const send = (token, auth) => worker.fetch(new Request('https://example.invalid/push', {
    method: 'POST', headers: { authorization: auth }, body: JSON.stringify({ token, message: '已收到任务' })
  }), env)
  const token = 'ab'.repeat(32)
  assert.equal((await send(token, '')).status, 403)
  assert.equal((await send('invalid', 'Bearer fixture')).status, 400)
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url, 'https://api.sandbox.push.apple.com/3/device/' + token)
    const [h, p, sig] = options.headers.authorization.slice(7).split('.')
    assert.ok(await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, keys.publicKey,
      Buffer.from(sig, 'base64url'), Buffer.from(h + '.' + p)))
    assert.equal(JSON.parse(options.body).aps.alert.body, '已收到任务')
    return Response.json({ reason: 'Unregistered' }, { status: 410 })
  })
  const res = await send(token, 'Bearer fixture')
  assert.equal(res.status, 410)
  assert.equal(res.headers.get('x-apns-reason'), 'Unregistered')
})
