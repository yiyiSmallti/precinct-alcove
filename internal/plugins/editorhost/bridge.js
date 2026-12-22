// Alcove's API for a plugin's pages: window.alcove, with document for an
// editor of a file and page for a page of the window.
(() => {
  'use strict'
  const base = new URL('.', document.currentScript.src).href
  const handlers = { theme: [], 'editor.flush': [] }
  const watchers = []
  let current = null
  let after = 0

  const fail = (code) => Object.assign(new Error(code), { code })
  const post = (path, body) => fetch(base + path, { method: 'POST', body })
  const report = (what) => { post('log', String(what).slice(0, 400)).catch(() => {}) }
  addEventListener('error', (e) => report(e.message))
  addEventListener('unhandledrejection', (e) => report((e.reason && e.reason.message) || e.reason))

  const paint = (dark) => {
    const root = document.documentElement
    root.classList.toggle('dark', dark)
    root.classList.toggle('light', !dark)
    root.style.colorScheme = dark ? 'dark' : 'light'
  }
  const load = async () => {
    const res = await fetch(base + 'document')
    if (!res.ok) throw fail('unavailable')
    const info = JSON.parse(res.headers.get('X-Document'))
    const bytes = await res.arrayBuffer()
    current = {
      version: info.version, readOnly: info.readOnly, fileType: info.fileType,
      content: info.kind === 'text'
        ? { kind: 'text', text: new TextDecoder('utf-8', { ignoreBOM: true }).decode(bytes) }
        : { kind: 'bytes', bytes }
    }
    return info
  }
  const ready = load().then((info) => {
    after = info.seq
    paint(info.dark)
    listen()
    return current
  })

  const emit = async (name, arg) => {
    for (const fn of handlers[name].slice()) await fn(arg)
  }
  const handle = async (ev) => {
    if (ev.type === 'theme') {
      paint(ev.dark)
      await emit('theme', { dark: ev.dark })
    } else if (ev.type === 'document') {
      await load()
      for (const fn of watchers.slice()) fn(current)
    } else if (ev.type === 'flush') {
      let why = ''
      try { await emit('editor.flush') } catch (e) { why = String((e && e.message) || e || 'failed') }
      await post('flushed?id=' + ev.id, why)
    }
  }
  const listen = async () => {
    for (;;) {
      try {
        const res = await fetch(base + 'events?after=' + after)
        if (!res.ok) return
        for (const ev of await res.json()) {
          after = Math.max(after, ev.seq)
          try { await handle(ev) } catch (e) { report((e && e.message) || e) }
        }
      } catch {
        await new Promise((done) => setTimeout(done, 1000))
      }
    }
  }

  const on = (name, fn) => {
    const list = handlers[name]
    if (!list) throw fail('unknown_event')
    list.push(fn)
    return () => { const i = list.indexOf(fn); if (i >= 0) list.splice(i, 1) }
  }
  const api = {
    get: () => ready.then(() => current),
    onDidChange(fn) {
      let off = false
      ready.then(() => { if (!off) { fn(current); watchers.push(fn) } })
      return () => { off = true; const i = watchers.indexOf(fn); if (i >= 0) watchers.splice(i, 1) }
    },
    async applyEdit({ baseVersion, content }) {
      await ready
      const body = content.kind === 'text' ? new Blob([content.text]) : content.bytes
      const res = await post('edit?base=' + baseVersion, body)
      if (!res.ok) throw fail((await res.text()).trim())
      if (current.version === baseVersion) current = { ...current, content }
    },
    // Keeps one edit in flight, sends the rest before a save, and settles
    // what another program wrote meanwhile.
    async session({ decode, encode, merge, debounceMs = 250 } = {}) {
      decode = decode || ((content) => (content.kind === 'text' ? content.text : content.bytes))
      encode = encode || ((value) => (typeof value === 'string' ? { kind: 'text', text: value } : { kind: 'bytes', bytes: value }))
      const doc = await api.get()
      let accepted = decode(doc.content)
      let value = accepted
      let version = doc.version
      let dirty = false
      let timer = 0
      let sending = null
      const replaced = []
      const tell = () => { for (const fn of replaced.slice()) fn(value) }
      let inFlight = false
      const take = (next) => {
        const outside = decode(next.content)
        version = next.version
        if ((dirty || inFlight) && merge) { value = merge(accepted, outside, value); dirty = true }
        else { value = outside; dirty = false }
        accepted = outside
        tell()
        if (dirty) later()
      }
      const send = async () => {
        while (dirty) {
          const sent = value
          const at = version
          dirty = false
          inFlight = true
          try {
            await api.applyEdit({ baseVersion: at, content: encode(sent) })
            if (version === at) accepted = sent
          } catch (e) {
            if (e.code !== 'conflict') { dirty = true; throw e }
            // The newer document may have come in while this one was sent.
            if (version === at) { await load(); take(current) }
            if (!merge) throw e
          } finally {
            inFlight = false
          }
        }
      }
      const flush = () => {
        clearTimeout(timer)
        sending = sending || send().finally(() => { sending = null })
        return sending
      }
      const later = () => { clearTimeout(timer); timer = setTimeout(() => { flush().catch(() => {}) }, debounceMs) }
      watchers.push((next) => { if (next.version !== version) take(next) })
      on('editor.flush', flush)
      return {
        get value() { return value },
        get readOnly() { return doc.readOnly },
        change(next) { if (!doc.readOnly) { value = next; dirty = true; later() } },
        onReplace(fn) { replaced.push(fn); return () => { const i = replaced.indexOf(fn); if (i >= 0) replaced.splice(i, 1) } },
        flush
      }
    }
  }

  // What the plugin's sidecar gives the page, and what the page asks of it.
  const value = () => (current.content.text ? JSON.parse(current.content.text) : null)
  const page = {
    data: () => ready.then(value),
    onDidChange: (fn) => api.onDidChange(() => fn(value())),
    async action(name, payload = {}) {
      const res = await post('action?name=' + encodeURIComponent(name), JSON.stringify(payload))
      if (!res.ok) throw new Error((await res.text()).trim() || 'failed')
    }
  }

  addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 's') {
      e.preventDefault()
      post('save').catch(() => {})
    }
  }, true)

  window.alcove = Object.freeze({ document: Object.freeze(api), page: Object.freeze(page), on, ready: ready.then(() => undefined) })
})()
