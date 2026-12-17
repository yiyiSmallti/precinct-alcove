// Embedded stdio adapter for the owner's external chats: it passes a task for
// the bot's own brain to the desktop host, which checks who is asking.
const { createConnection } = require('node:net')
const { createInterface } = require('node:readline')
const tools = [
  {
    name: 'bot_task',
    description: 'Hand a piece of work to your own main self in Alcove, which has your long-term memory, to-dos, schedules, cards, coding tasks and sandbox. The owner approves it in this chat first. It returns at once; progress, questions and the result are posted to this thread by themselves, so do not wait or poll.',
    inputSchema: {
      type: 'object', additionalProperties: false, required: ['title', 'body'],
      properties: {
        title: { type: 'string', description: 'What to do, in one line' },
        body: { type: 'string', description: 'Everything needed to do it without seeing this chat' },
        workspace: { type: 'string', description: 'For coding work: the name or id of the owner’s project, when they named one' }
      }
    }
  },
  {
    name: 'bot_task_answer',
    description: 'Pass the owner’s answer on to a task from this thread that is waiting with a question.',
    inputSchema: {
      type: 'object', additionalProperties: false, required: ['id', 'text'],
      properties: {
        id: { type: 'string', description: 'The task id' },
        text: { type: 'string', description: 'The owner’s answer, in their words' }
      }
    }
  }
]
const pending = new Map()
function send (stream, frame) {
  stream.write(JSON.stringify({ jsonrpc: '2.0', ...frame }) + '\n')
}
function call (id, params) {
  const reply = (text, isError) => send(process.stdout, { id, result: { content: [{ type: 'text', text }], isError } })
  const session = params._meta?.['alcove/sessionId']
  if (!session || !tools.some(t => t.name === params.name)) return reply('只能在外部聊天的会话里使用', true)
  const socket = createConnection(process.env.ALCOVE_PLUGIN_HOST)
  pending.set(id, socket)
  function finish (result) {
    if (!pending.delete(id)) return
    socket.destroy()
    reply(result?.text || '没有连上 Alcove，任务没有交出去', !result?.ok)
  }
  socket.on('error', () => finish()).on('close', () => finish())
  socket.once('connect', () => send(socket, { id: 1, method: 'host.hello', params: {
    protocol: 'alcove-plugin/1', token: process.env.ALCOVE_PLUGIN_HOST_TOKEN
  } }))
  createInterface({ input: socket }).on('line', line => {
    let msg
    try { msg = JSON.parse(line) } catch { return finish() }
    if (msg.error) return finish()
    if (msg.id === 1) send(socket, { id: 2, method: params.name, params: { ...params.arguments, session } })
    if (msg.id === 2) finish(msg.result)
  }).on('error', () => finish())
}
createInterface({ input: process.stdin }).on('line', line => {
  let msg
  try { msg = JSON.parse(line) } catch { return }
  const { id, method, params = {} } = msg
  if (method === 'notifications/cancelled') pending.get(params.requestId)?.destroy()
  if (id === undefined) return
  const reply = result => send(process.stdout, { id, result })
  switch (method) {
    case 'initialize': return reply({ protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'alcove-bot', version: '1' } })
    case 'tools/list': return reply({ tools })
    case 'tools/call': return call(id, params)
    case 'ping': return reply({})
    default: send(process.stdout, { id, error: { code: -32601, message: 'Unknown method' } })
  }
}).on('close', () => { for (const socket of pending.values()) socket.destroy() })
