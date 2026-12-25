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

test('what an alert is about reaches the phone as opaque ids', async t => {
  const keys = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify'])
  const env = { PUSH_SECRET: 'fixture', KEY_ID: 'data', TEAM_ID: 'test',
    APNS_KEY: Buffer.from(await crypto.subtle.exportKey('pkcs8', keys.privateKey)).toString('base64') }
  let sent
  t.mock.method(globalThis, 'fetch', async (_, options) => {
    sent = { ...JSON.parse(options.body), collapse: options.headers['apns-collapse-id'] }
    return new Response(null, { status: 200 })
  })
  const send = async (more, message = '有操作等你审批') => {
    sent = undefined
    const res = await worker.fetch(new Request('https://example.invalid/push', {
      method: 'POST', headers: { authorization: 'Bearer fixture' },
      body: JSON.stringify({ token: 'ab'.repeat(32), message, ...more })
    }), env)
    return res.status
  }
  const plain = { aps: { alert: { title: 'AlcoveGO', body: '有操作等你审批' }, sound: 'default' }, collapse: undefined }

  // An older desktop's request makes the same payload as ever.
  assert.equal(await send({}), 200)
  assert.deepEqual(sent, plain)

  const data = { d: 'a1b2', w: 'ws-1', s: 'chat-1', k: 'approval', r: 'req:1', b: 'org:bot', n: 2 }
  assert.equal(await send({ data, id: 'ABC234' }), 200)
  assert.deepEqual(sent, {
    aps: { ...plain.aps, category: 'ALCOVE_APPROVAL', 'thread-id': 'chat-1', 'mutable-content': 1 },
    alcove: data, collapse: 'ABC234'
  })

  // Names, paths, unknown keys and wrong types stay out; the alert goes on.
  assert.equal(await send({ data: { k: 'later', s: '/Users/me/project', w: '我的项目', r: 'x'.repeat(129), b: { a: 1 }, n: -1, title: 'x', d: 'dev' }, id: 'a\nb' }), 200)
  assert.deepEqual(sent.alcove, { d: 'dev' })
  assert.equal(sent.aps.category, 'ALCOVE_OTHER')
  assert.equal('thread-id' in sent.aps, false)
  assert.equal(sent.collapse, undefined)
  for (const bad of [null, [], 'x', 1, {}, { title: 'x' }]) {
    assert.equal(await send({ data: bad }), 200)
    assert.deepEqual(sent, plain)
  }

  // Counted in UTF-16 units, as the desktop trims.
  assert.equal(await send({}, '😀'.repeat(50)), 200)
  assert.equal(await send({}, '😀'.repeat(50) + 'x'), 400)
})
