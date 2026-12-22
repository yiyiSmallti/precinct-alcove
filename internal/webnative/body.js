// Keeps what the page's own fetch and XMLHttpRequest get while the network
// panel is open, so that it can show a body without asking the site again.
// Evaluated with 'start', 'stop' or 'read'.
async (op, limit, method, url) => {
  const key = Symbol.for('alcove.browser.bodies')
  let log = window[key]
  if (op === 'stop') { log?.stop(); delete window[key]; return true }
  if (op === 'start') {
    if (log) return true
    const rows = [], undo = []
    log = {rows, stop () { for (const fn of undo.splice(0)) fn() }}
    Object.defineProperty(window, key, {value:log, configurable:true})
    const keep = (method, url, type, text, cut) => {
      rows.push({method:String(method).toUpperCase(), url, type:type || '', text, cut})
      if (rows.length > 60) rows.shift()
    }
    const textual = type => !type || /^text\/|json|xml|javascript|ecmascript|x-www-form-urlencoded|graphql/i.test(type)
    async function drain (response, method, url) {
      const type = response.headers.get('content-type')
      if (!textual(type)) return keep(method, url, type, null, false)
      const reader = response.body?.getReader()
      if (!reader) return
      const decoder = new TextDecoder()
      let text = '', size = 0
      for (;;) {
        const {done, value} = await reader.read()
        if (done) break
        size += value.length
        text += decoder.decode(value, {stream:true})
        if (size > limit) { reader.cancel().catch(() => {}); break }
      }
      keep(method, url, type, text.slice(0, limit), size > limit)
    }
    const original = window.fetch
    const replacement = function (...args) {
      const promise = original.apply(this, args)
      promise.then(r => {
        // A stream of events never ends: copying one would hold it all.
        if (r.type === 'opaque' || r.bodyUsed || /event-stream/i.test(r.headers.get('content-type') || '')) return
        const method = args[1]?.method || args[0]?.method || 'GET'
        drain(r.clone(), method, r.url).catch(() => {})
      }, () => {})
      return promise
    }
    window.fetch = replacement
    undo.push(() => { if (window.fetch === replacement) window.fetch = original })
    const proto = XMLHttpRequest.prototype, opened = proto.open, methods = new WeakMap()
    const open = function (...args) {
      if (!methods.has(this)) this.addEventListener('load', () => {
        try {
          const type = this.getResponseHeader('content-type')
          const text = this.responseType === '' || this.responseType === 'text' ? this.responseText
            : this.responseType === 'json' ? JSON.stringify(this.response) : null
          keep(methods.get(this), this.responseURL, type, text?.slice(0, limit) ?? null, (text?.length || 0) > limit)
        } catch {}
      })
      methods.set(this, args[0])
      return opened.apply(this, args)
    }
    proto.open = open
    undo.push(() => { if (proto.open === open) proto.open = opened })
    return true
  }
  const bare = u => u.replace(/#.*/, '')
  const row = log?.rows.findLast(r => r.method === method && bare(r.url) === bare(url))
  return row || null
}
