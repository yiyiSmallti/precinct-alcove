(() => {
  if (window !== top) return
  const rows = []
  let start = -1
  const text = v => {
    if (v == null || typeof v !== 'object') return String(v).slice(0, 512)
    if (v instanceof Error) return String(v).slice(0, 512)
    return Object.prototype.toString.call(v)
  }
  const add = (level, args) => {
    try {
      const line = args.slice(0, 8).map(text).join(' ').slice(0, 1000)
      rows.push(level + ' · ' + line)
      if (rows.length > 200) rows.shift()
    } catch {}
  }
  for (const level of ['debug', 'log', 'info', 'warn', 'error']) {
    const original = console[level]
    console[level] = function (...args) {
      add(level, args)
      return original.apply(this, args)
    }
  }
  addEventListener('error', e => add('error', [e.message]))
  addEventListener('unhandledrejection', e => add('promise', [e.reason]))
  // When the user's own hand was last on the page: a script's events, the
  // Agent's too, are not trusted. A page cannot set it.
  const now = Date.now
  let touched = 0
  for (const type of ['pointerdown', 'keydown']) addEventListener(type, e => { if (e.isTrusted) touched = now() }, true)
  Object.defineProperty(window, '__alcoveTouched', { get: () => touched })
  // Read Resource Timing without changing fetch/XHR or consuming response bodies.
  window.__alcoveRecords = (panel, clear) => {
    if (panel === 'console') {
      if (clear) rows.length = 0
      return JSON.stringify(rows.slice().reverse())
    }
    if (clear) start = performance.now()
    const list = [...performance.getEntriesByType('navigation'), ...performance.getEntriesByType('resource')]
    return JSON.stringify(list.filter(r => r.startTime > start).slice(-200).reverse().map(r => {
      let address = ''
      try {
        const u = new URL(r.name)
        address = /^https?:$/.test(u.protocol) ? u.origin + u.pathname : u.protocol
      } catch {}
      return [r.initiatorType || 'document', r.responseStatus || '', Math.round(r.duration) + ' ms',
        r.transferSize ? r.transferSize + ' B' : '', address.slice(0, 700)].filter(Boolean).join(' · ')
    }))
  }
})()
