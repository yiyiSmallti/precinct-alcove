// Embedded stdio adapter. The desktop host reads and fills the PDF forms.
const { createConnection } = require('node:net')
const { createInterface } = require('node:readline')
const str = description => ({ type: 'string', description })
const tool = (name, description, properties, required = []) => ({ name, description, inputSchema: { type: 'object', additionalProperties: false, required, properties } })
const tools = [
  tool('alcove_pdf_form_fields', 'List the fillable fields of a PDF form (AcroForm): each field’s full name, type (text, checkbox, radio, combo, list, signature), current value, options, page, and whether it is read-only or required. XFA forms are not supported and are reported as such.', {
    path: str('The PDF, relative to the working directory')
  }, ['path']),
  tool('alcove_pdf_form_fill', 'Fill in fields of a PDF form and write the result to a new PDF; the original is left as it is. Use the names from alcove_pdf_form_fields. Text fields take a string; check boxes take true or false; radio buttons, drop-downs and lists take one of their options (value or label), a list that takes several takes an array; "Off" clears a check box or radio buttons. Fields not named keep their values.', {
    path: str('The PDF to fill, relative to the working directory'),
    output: str('Where to write the filled PDF, relative to the working directory; must not exist yet and must end in .pdf'),
    values: { type: 'object', description: 'Field name to value: a string, true or false, or an array of strings', additionalProperties: true }
  }, ['path', 'output', 'values'])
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
    reply(result?.text || 'PDF 表单工具现在不可用', !result?.ok)
  }
  socket.on('error', () => finish()).on('close', () => finish())
  socket.once('connect', () => send(socket, { id: 1, method: 'host.hello', params: {
    protocol: 'alcove-plugin/1', token: process.env.ALCOVE_PLUGIN_HOST_TOKEN
  } }))
  createInterface({ input: socket }).on('line', line => {
    let msg
    try { msg = JSON.parse(line) } catch { return finish() }
    if (msg.error) return finish({ text: msg.error.message })
    if (msg.id === 1) send(socket, { id: 2, method: 'pdf.call', params: { tool: params.name, args: params.arguments || {} } })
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
    case 'initialize': return reply({ protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'alcove-pdf', version: '1' } })
    case 'tools/list': return reply({ tools })
    case 'tools/call': return call(id, params)
    case 'ping': return reply({})
    default: send(process.stdout, { id, error: { code: -32601, message: 'Unknown method' } })
  }
}).on('close', () => { for (const socket of pending.values()) socket.destroy() })
