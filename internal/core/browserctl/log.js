(op, limit) => {
  const key = Symbol.for('alcove.browser.log')
  let log = window[key]
  if (op === 'capture_start' || op === 'resume' && !log) {
    log?.stop()
    const undo = []
    log = window[key] = {console:[], network:[], pending:0, last:0, dropped:{}, active:true, stop () {
      for (const fn of undo.splice(0)) fn()
      this.active = false
    }}
    function record (kind, entry) {
      if (!log.active) return
      if (log[kind].length >= 500) { log[kind].shift(); log.dropped[kind] = true }
      log[kind].push(entry)
    }
    function wrap (object, name, handler) {
      const orig = object[name]
      const replacement = function (...args) { return handler(this, orig, args) }
      object[name] = replacement
      undo.push(() => { if (object[name] === replacement) object[name] = orig })
    }
    function message (level, items) {
      try {
        const text = items.map(x => {
          try { return typeof x === 'object' && !(x instanceof Error) ? JSON.stringify(x) : String(x) }
          catch { return '[object]' }
        }).join(' ').slice(0, 4096)
        record('console',{level,text})
      } catch {}
    }
    for (const level of ['log','info','warn','error','debug','trace']) {
      wrap(console,level,(self,fn,args) => { message(level,args); return fn.apply(self,args) })
    }
    for (const type of ['error','unhandledrejection']) {
      const handler = event => message('error',[event.message || event.reason])
      addEventListener(type,handler)
      undo.push(() => removeEventListener(type,handler))
    }
    const recent = new Map()
    function begin (url, method) {
      const address = new URL(url,location.href)
      address.username = address.password = ''
      const item = {url:address.href.slice(0,4096), method, timestamp:Date.now()}
      recent.set(item.url, performance.now())
      if (recent.size > 500) recent.delete(recent.keys().next().value)
      record('network',item)
      log.pending++
      let completed = false
      return (status, mimeType) => {
        if (completed) return
        completed = true
        log.pending--; log.last = performance.now()
        Object.assign(item,{status,mimeType})
      }
    }
    wrap(window,'fetch',(self,fn,args) => {
      const promise = fn.apply(self,args)
      try {
        const [req,opts] = args
        const done = begin(req.url || req,opts?.method || req.method || 'GET')
        promise.then(r => done(r.status,r.headers.get('content-type')), () => done(0))
      } catch {}
      return promise
    })
    const requests = new WeakMap()
    wrap(XMLHttpRequest.prototype,'open',(xhr,fn,args) => {
      const result = fn.apply(xhr,args)
      requests.set(xhr,args)
      return result
    })
    wrap(XMLHttpRequest.prototype,'send',(xhr,fn,args) => {
      const [method,url] = requests.get(xhr) || []
      let done
      if (url) {
        done = begin(url,method)
        xhr.addEventListener('loadend',() => done(xhr.status,xhr.getResponseHeader('content-type')),{once:true})
      }
      try { return fn.apply(xhr,args) } catch (err) { done?.(0); throw err }
    })
    if (window.PerformanceObserver) {
      const observer = new PerformanceObserver(list => {
        for (const resource of list.getEntries()) {
          if (['fetch','xmlhttprequest'].includes(resource.initiatorType) && recent.has(resource.name)) continue
          record('network',{url:resource.name.slice(0,4096), method:'GET', status:resource.responseStatus || undefined,
            timestamp:performance.timeOrigin + resource.startTime})
        }
      })
      try { observer.observe({type:'resource',buffered:op === 'resume'}) } catch { observer.observe({entryTypes:['resource']}) }
      undo.push(() => observer.disconnect())
    }
  }
  if (op === 'capture_stop' || op === 'reset') log?.stop()
  if (op === 'reset') { delete window[key]; delete window[Symbol.for('alcove.browser.refs')] }
  if (op === 'network' || op === 'console') {
    const entries = log?.[op] || []
    return {entries:entries.slice(-limit),truncated:!!log?.dropped[op] || limit > 0 && entries.length > limit,active:!!log?.active}
  }
  return {active:!!log?.active}
}
