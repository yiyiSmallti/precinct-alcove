// Runs the web client's script (its path is the argument) on a stand-in for
// the DOM and for the server, whose answers the checks release one by one.
const fs = require('fs'), vm = require('vm'), assert = require('assert')
const script = fs.readFileSync(process.argv[2], 'utf8').match(/<script>([\s\S]*)<\/script>/)[1]

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.dataset = {}; this.value = ''; this.own = ''; this.hidden = false; this.disabled = false }
  get textContent() { return this.own + this.children.map(c => c.textContent ?? c).join('') }
  set textContent(v) { this.own = v; this.children = [] }
  append(...c) { for (const x of c) { if (x instanceof El) x.parent = this; this.children.push(x) } }
  replaceChildren(...c) { this.own = ''; this.children = []; this.append(...c) }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter(x => x !== this) }
  setAttribute() {}
  find(label) { for (const c of this.children) if (c instanceof El) { if (c.tag === 'button' && c.textContent === label) return c; const x = c.find(label); if (x) return x } }
}
const els = {}, $ = id => els[id] ??= new El(id)
const calls = [], held = {}
let state = { role: 'full', workspaces: [{ ID: 'w', Name: '项目', Tasks: [{ ID: 'chat-1', Title: '任务', Running: false }, { ID: 'term-1', Title: '终端', Terminal: true }] }], entries: [], alive: true }
async function fetch(_, { body }) {
  const r = JSON.parse(body)
  calls.push(r)
  let out = r.action === 'state' ? state : r.action === 'send' ? { sessionId: r.task || 'chat-1' } : {}
  if (r.action in held) out = await new Promise(ok => held[r.action] = ok)
  return { ok: true, status: 200, json: async () => JSON.parse(JSON.stringify(out)), text: async () => '' }
}
vm.runInNewContext(script, {
  document: { getElementById: $, createElement: t => new El(t) }, sessionStorage: { getItem: () => 'token', setItem() {}, removeItem() {} },
  Option: class extends El { constructor(t, v) { super('option'); this.own = t; this.value = v } }, location: { reload() {} },
  fetch, setTimeout: () => 0, clearTimeout() {}, AbortSignal: { timeout() {} },
})
const tick = () => new Promise(r => setTimeout(r, 5))
const sent = a => calls.filter(c => c.action === a)
const submit = text => { $('message').value = text; $('compose').onsubmit({ preventDefault() {} }) }
const poll = async () => { $('tasks').children[0].onclick(); await tick() }

;(async () => {
  await tick()
  await poll()
  assert($('cancel').hidden, '空闲任务不该有「停止」')

  // A start that hangs holds up neither an approval nor a second one, and a
  // repeated click says why nothing happens.
  state.approvals = [1, 2].map(n => ({ workspaceId: 'w', request: { requestId: 'r' + n, sessionId: 'chat-1', toolName: 'shell', reason: '' } }))
  held.start = null
  $('start').onclick(); await tick()
  assert($('start').disabled)
  $('start').onclick(); await tick()
  assert.equal(sent('start').length, 1)
  assert($('status').textContent.includes('还没有完成'))
  await poll() // the page goes on polling meanwhile
  const card = $('alerts').children[0]
  card.find('允许一次').onclick(); await tick()
  assert.deepEqual(sent('approve').map(c => [c.requestID, c.outcome]), [['r1', 'allowed-once']])
  held.start({}); delete held.start; await tick()
  assert(!$('start').disabled)
  assert.equal($('status').textContent, '')

  // A message shows at once, and once only when the conversation has it.
  submit('你好'); await tick()
  assert.equal($('message').value, '')
  assert($('thread').textContent.includes('已发送，等待处理'))
  state.entries = [{ kind: 'user', text: '你好' }, { kind: 'assistant', text: '正在看' }, { kind: 'tool', toolName: 'shell', output: '第一行' }]
  state.workspaces[0].Tasks[0].Running = true
  await poll()
  assert.equal($('thread').textContent.split('你好').length, 2)
  assert(!$('thread').textContent.includes('等待处理'))
  assert($('thread').textContent.includes('第一行'))
  assert($('title').textContent.includes('运行中') && $('tasks').textContent.includes('运行中'))
  assert(!$('cancel').hidden)
  $('cancel').onclick(); await tick()
  assert.equal(sent('cancel')[0].task, 'chat-1')

  // Keys and lines typed while one is on its way follow it, in order.
  $('tasks').children[1].onclick(); await tick()
  held.input = null
  const key = k => $('screen').onkeydown({ key: k, preventDefault() {} })
  key('a'); await tick()
  key('b'); $('keys').find('Ctrl+C').onclick()
  submit('ls'); submit('ls')
  assert.equal(sent('input').length, 1)
  const first = held.input; delete held.input; first({}); await tick()
  assert.deepEqual(sent('input').map(c => c.text), ['a', 'b\x03', 'ls\r'])
  assert(sent('input').every(c => c.task === 'term-1'))
  assert.equal($('message').value, '')
})().catch(e => { console.error(e); process.exit(1) })
