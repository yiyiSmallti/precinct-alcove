// Embedded stdio adapter. The desktop host owns the mailbox.
const { createConnection } = require('node:net')
const { createInterface } = require('node:readline')
const str = description => ({ type: 'string', description })
const list = description => ({ type: 'array', items: { type: 'string' }, description })
const self = str('Your own address, session:<workspace>/<session>. Only needed when a call answers that it cannot tell who you are; mail you receive states it.')
const priority = { type: 'string', enum: ['normal', 'high', 'urgent'], description: 'normal and high wait until the recipient is idle, high goes first; urgent interrupts its current turn. Default normal.' }
const tool = (name, description, properties, required = []) => ({ name, description, inputSchema: { type: 'object', additionalProperties: false, required, properties: { ...properties, self } } })
const tools = [
  tool('alcove_mail_peers', 'List the agents, bots and cards that can receive mail, with their addresses and whether they are busy. Set devices to include the user’s other paired computers.', { devices: { type: 'boolean' } }),
  tool('alcove_mail_send', 'Send a message to another agent. It is stored, delivered once the recipient is idle and wakes it; a computer that is offline gets it when it is back. Report finished work with type worker_done. Do not send mail the recipient has no use for.', {
    to: str('An address from alcove_mail_peers, "user" for the owner, or a group of the agents running on this computer: @all, @idle, @claude, @codex'),
    type: { type: 'string', enum: ['status', 'handoff', 'worker_done', 'merge_ready', 'escalation'], description: 'escalation interrupts like urgent. Default status.' },
    priority, subject: str('One line'), body: str('The message')
  }, ['to', 'body']),
  tool('alcove_mail_reply', 'Reply to a message by its id. The first reply to a question is its answer and releases the work that waits for it.', { id: str('Message id'), body: str('The reply; for a question with options, one of them') }, ['id', 'body']),
  tool('alcove_mail_check', 'Read your mail now instead of waiting for delivery, and acknowledge messages you have dealt with. Unacknowledged ones come again.', { ack: list('Ids you have dealt with') }),
  tool('alcove_mail_ask', 'Ask the user, or another agent, a question. Waits briefly for the answer; a later one arrives as mail. Name a card in hold to keep it from going on before the answer.', {
    to: str('Default "user"'), question: str('The question'), options: list('Possible answers, at most 12'), hold: str('card:<id> that must wait for the answer'), priority,
    wait_seconds: { type: 'number', description: '0 to 45, default 30' }
  }, ['question']),
  tool('alcove_mail_withdraw', 'Take back a question you asked; what it held goes on.', { id: str('Message id of the question') }, ['id']),
  tool('alcove_mail_wait', 'Be told by mail once other work has ended: all of it, or any of it. Returns at once; end your turn instead of polling.', {
    tasks: list('card:<id>, session:<workspace>/<session> (ends when it sends you worker_done, or if it has since you last wrote to it), or "children" with card'), any: { type: 'boolean', description: 'true: the first one is enough' }, card: str('card:<id> that must not go on before')
  }, ['tasks'])
]
const pending = new Map()
function send (stream, frame) {
  stream.write(JSON.stringify({ jsonrpc: '2.0', ...frame }) + '\n')
}
function call (id, params) {
  const reply = (text, isError) => send(process.stdout, { id, result: { content: [{ type: 'text', text }], isError } })
  if (!tools.some(t => t.name === params.name)) return reply('没有这个工具', true)
  const socket = createConnection(process.env.ALCOVE_PLUGIN_HOST)
  pending.set(id, socket)
  function finish (result) {
    if (!pending.delete(id)) return
    socket.destroy()
    reply(result?.text || '信箱现在不可用', !result?.ok)
  }
  socket.on('error', () => finish()).on('close', () => finish())
  socket.once('connect', () => send(socket, { id: 1, method: 'host.hello', params: {
    protocol: 'alcove-plugin/1', token: process.env.ALCOVE_PLUGIN_HOST_TOKEN
  } }))
  createInterface({ input: socket }).on('line', line => {
    let msg
    try { msg = JSON.parse(line) } catch { return finish() }
    if (msg.error) return finish({ text: msg.error.message })
    if (msg.id === 1) send(socket, { id: 2, method: 'mail.call', params: { tool: params.name, args: params.arguments || {}, session: params._meta?.['alcove/sessionId'] || '' } })
    if (msg.id === 2) finish(msg.result)
  })
}
createInterface({ input: process.stdin }).on('line', line => {
  let msg
  try { msg = JSON.parse(line) } catch { return }
  const { id, method, params = {} } = msg
  if (method === 'notifications/cancelled') pending.get(params.requestId)?.destroy()
  if (id === undefined) return
  const reply = result => send(process.stdout, { id, result })
  switch (method) {
    case 'initialize': return reply({ protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'alcove-mail', version: '1' } })
    case 'tools/list': return reply({ tools })
    case 'tools/call': return call(id, params)
    case 'ping': return reply({})
    default: send(process.stdout, { id, error: { code: -32601, message: 'Unknown method' } })
  }
}).on('close', () => { for (const socket of pending.values()) socket.destroy() })
