// One host connection per call. Closing it also cancels a pending wait or
// confirmation in the desktop. No workspace or filesystem authority on stdin.
const { createConnection } = require('node:net')
const { createInterface } = require('node:readline')
const pending = new Map()
const send = (stream, msg) => stream.write(JSON.stringify({jsonrpc:'2.0', ...msg}) + '\n')
const reply = (id,result) => send(process.stdout,{id,result})
const fail = (id,message) => reply(id,{isError:true,content:[{type:'text',text:message}]})

function host (id, list, params) {
  const socket = createConnection(process.env.ALCOVE_PLUGIN_HOST)
  pending.set(id, socket)
  const finish = (result, error) => {
    if (pending.get(id) !== socket) return
    pending.delete(id)
    socket.destroy()
    if (error) return fail(id,error)
    if (list) return reply(id,result)
    if (result?.image && /^browser_(full_)?screenshot$/.test(params.name)) {
      const content = [{type:'image',mimeType:result.mimeType,data:result.image}]
      if (result.annotations) content.push({type:'text',text:JSON.stringify(result.annotations)})
      if (result.truncated) content.push({type:'text',text:'页面过长，图片只到前 8000 像素'})
      return reply(id,{content})
    }
    reply(id,{content:[{type:'text',text:JSON.stringify(result ?? null)}]})
  }
  const cancel = () => finish(null,'浏览器调用已取消或不可用')
  socket.on('error',cancel).on('close',cancel)
  socket.once('connect',() => send(socket,{id:1,method:'host.hello',params:{
    protocol:'alcove-plugin/1',token:process.env.ALCOVE_PLUGIN_HOST_TOKEN
  }}))
  createInterface({input:socket}).on('line',line => {
    let msg
    try { msg = JSON.parse(line) } catch { return cancel() }
    if (msg.error) return finish(null,msg.error.message)
    if (msg.id === 1) send(socket,{id:2,method:list?'browser.tools':'browser.call',
      params:list?{}:{name:params.name,arguments:params.arguments ?? {},session:params._meta?.['alcove/sessionId']}})
    if (msg.id === 2) finish(msg.result)
  })
}

createInterface({input:process.stdin}).on('line',line => {
  let msg
  try { msg = JSON.parse(line) } catch { return }
  if (!msg) return
  const {id,method,params} = msg
  if (method === 'notifications/cancelled') pending.get(params?.requestId)?.destroy()
  if (id === undefined || pending.has(id)) return
  switch (method) {
    case 'initialize': return reply(id,{protocolVersion:'2025-06-18',capabilities:{tools:{}},serverInfo:{name:'alcove-browser',version:'1'}})
    case 'ping': return reply(id,{})
    case 'tools/list': return host(id,true,{})
    case 'tools/call': return host(id,false,params || {})
    default: send(process.stdout,{id,error:{code:-32601,message:'Unknown method'}})
  }
}).on('close',() => { for (const socket of pending.values()) socket.destroy() })
