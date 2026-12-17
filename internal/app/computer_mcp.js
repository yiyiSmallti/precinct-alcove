// Stdio only. Authorization and tool schemas live in the desktop process.
const net = require('node:net')
const readline = require('node:readline')
const pending = new Map()
function send(stream, msg) {
  stream.write(JSON.stringify({jsonrpc: '2.0', ...msg}) + '\n')
}
function request(id, method, params) {
  const socket = net.createConnection(process.env.ALCOVE_PLUGIN_HOST)
  pending.set(id, socket)
  function done(result) {
    if (!pending.delete(id)) return
    socket.destroy()
    send(process.stdout, {id, result: result ?? {isError: true, content: [{type: 'text', text: '电脑操作不可用，请检查 MCP 中的授权并重新打开任务'}]}})
  }
  socket.setTimeout(30000, () => done())
  socket.on('error', () => done()).on('close', () => done())
  socket.on('connect', () => send(socket, {id: 1, method: 'host.hello', params: {
    protocol: 'alcove-plugin/1', token: process.env.ALCOVE_PLUGIN_HOST_TOKEN
  }}))
  readline.createInterface({input: socket}).on('line', line => {
    let reply
    try { reply = JSON.parse(line) } catch { return done() }
    if (reply.error) return done()
    if (reply.id === 1) send(socket, {id: 2, method, params})
    if (reply.id === 2) done(reply.result)
  })
}
readline.createInterface({input: process.stdin}).on('line', line => {
  let msg
  try { msg = JSON.parse(line) } catch { return }
  const {id, method, params = {}} = msg
  if (method === 'notifications/cancelled') pending.get(params.requestId)?.destroy()
  if (id === undefined) return
  switch (method) {
    case 'initialize': return send(process.stdout, {id, result: {protocolVersion: '2025-06-18',
      capabilities: {tools: {}}, serverInfo: {name: 'alcove-computer', version: '1'}}})
    case 'ping': return send(process.stdout, {id, result: {}})
    case 'tools/list': return request(id, 'computer.list', {})
    case 'tools/call': return request(id, 'computer.call', {name: params.name, arguments: params.arguments, session: params._meta?.['alcove/sessionId']})
    default: send(process.stdout, {id, error: {code: -32601, message: 'Unknown method'}})
  }
}).on('close', () => { for (const socket of pending.values()) socket.destroy() })
