// Intelligent UI: the compiler and runtime of ```ui blocks in replies.
//
// A block is Markdown, JSX and <script> pieces in the order they read. The
// compiler turns what has arrived into a program (an unfinished tag closes
// itself), the runtime runs it and keeps its state by hook position, and the
// host draws the plain JSON tree that comes out. The desktop runs this file
// in goja and draws native views; the phones run it in an isolated page.
// It has no DOM, network, timers or files, and must stay plain ES2017.
(function (global) {
  'use strict'
  const MAX_SOURCE = 64 * 1024
  const MAX_NODES = 3000
  const MAX_DEPTH = 40

  const BUILTIN = new Set(['Box', 'Row', 'Grid', 'Card', 'Divider', 'Text', 'Heading', 'Markdown', 'Badge', 'Callout',
    'Metric', 'Progress', 'Chart', 'Table', 'Timeline', 'Tabs', 'Tab', 'Details', 'Button', 'Slider', 'NumberInput',
    'Input', 'Toggle', 'Checkbox', 'Select', 'Segmented', 'Svg'])
  // The HTML a model writes by habit still means something.
  const ALIAS = {
    div: ['Box'], section: ['Box'], article: ['Box'], main: ['Box'], ul: ['Box'], ol: ['Box'], form: ['Box'],
    p: ['Text'], span: ['Text'], li: ['Text'], label: ['Text'], small: ['Text'],
    h1: ['Heading', { level: 1 }], h2: ['Heading', { level: 2 }], h3: ['Heading', { level: 3 }], h4: ['Heading', { level: 3 }],
    button: ['Button'], hr: ['Divider'], svg: ['Svg'], b: ['Text', { bold: true }], strong: ['Text', { bold: true }],
    Column: ['Box'], Stack: ['Box'], Flex: ['Row'], Tag: ['Badge'], Accordion: ['Details'], Switch: ['Toggle']
  }
  const INLINE = { b: 'b', strong: 'b', i: 'i', em: 'i', code: 'c', mark: 'h' }
  const TEXTY = new Set(['Text', 'Heading', 'Badge', 'Button'])
  const SVG_TAGS = new Set(['g', 'path', 'rect', 'circle', 'ellipse', 'line', 'polyline', 'polygon', 'text', 'tspan',
    'defs', 'linearGradient', 'radialGradient', 'stop', 'clipPath'])
  const SVG_CAMEL = new Set(['viewBox', 'gradientUnits', 'gradientTransform', 'clipPathUnits', 'preserveAspectRatio', 'spreadMethod', 'pathLength'])
  const OP_WORDS = new Set(['return', 'typeof', 'case', 'in', 'of', 'delete', 'void', 'new', 'else', 'do', 'throw', 'default'])
  const TRUNCATED = { truncated: true }

  // ---- compiler ----

  const isTag = (s, i) => s[i] === '<' && (s[i + 1] === '>' || /^<[A-Za-z][\w.]*(?=[\s/>]|$)/.test(s.slice(i, i + 80)))
  // A word's own tag begins a paragraph, not a component.
  const isBlock = (s, i) => isTag(s, i) && !/^<(?:b|strong|i|em|code|mark)[\s>]/.test(s.slice(i, i + 10))
  const jsLine = /^(?:(?:const|let|var)\s+[[{\w$].*=|(?:async\s+)?function\s+[\w$]+\s*\(|export\s+default\s|import\s.*\sfrom\s)/

  class Parser {
    constructor (src, streaming) {
      this.s = src
      this.i = 0
      this.n = src.length
      this.streaming = streaming
      this.main = ''
    }

    fail (msg) {
      if (this.streaming) throw TRUNCATED
      const line = this.s.slice(0, this.i).split('\n').length
      throw new SyntaxError('第 ' + line + ' 行：' + msg)
    }

    // document is the program's body: the pieces in order.
    document () {
      let out = ''
      try {
        while (this.i < this.n) {
          const m = /^\s*/.exec(this.s.slice(this.i))
          this.i += m[0].length
          if (this.i >= this.n) break
          out += this.piece()
        }
      } catch (e) {
        if (e !== TRUNCATED) throw e
      }
      if (this.main) out += '$put(function(){return h(' + this.main + ',null)});\n'
      return out
    }

    piece () {
      const s = this.s
      const rest = s.slice(this.i, this.i + 200)
      if (/^<script\b/.test(rest)) {
        const open = s.indexOf('>', this.i)
        const end = open < 0 ? -1 : s.indexOf('<' + '/script>', open)
        if (end < 0) this.fail('script 没有结束标签')
        const code = this.script(s.slice(open + 1, end))
        this.i = end + 9
        return code
      }
      if (rest.startsWith('<!--')) {
        const end = s.indexOf('-->', this.i)
        if (end < 0) this.fail('注释没有结束')
        this.i = end + 3
        return ''
      }
      // The start of a tag still arriving is not text.
      if (this.streaming && /^<[\w!/-]*$/.test(s.slice(this.i))) throw TRUNCATED
      if (isBlock(s, this.i)) return '$put(function(){return ' + this.element() + '});\n'
      if (rest[0] === '{') {
        const at = this.i
        this.i++
        const code = this.js('}')
        if (/^[ \t]*(\n|$)/.test(s.slice(this.i))) return code.trim() ? '$put(function(){return ' + code + '});\n' : ''
        this.i = at
      }
      if (jsLine.test(rest.split('\n')[0])) return this.script(this.statement())
      return this.markdown()
    }

    script (body) {
      body = body.replace(/^[ \t]*import\s[^\n]*$/gm, '')
      const main = /^[ \t]*export\s+default\s+(?:function\s+)?([A-Za-z_$][\w$]*)/m.exec(body)
      if (main) {
        this.main = main[1]
        body = body.replace(/^([ \t]*)export\s+default\s+function/m, '$1function').replace(/^[ \t]*export\s+default\s+[\w$]+;?[ \t]*$/m, '')
      }
      const p = new Parser(body.replace(/^([ \t]*)export\s+(?=const|let|function)/gm, '$1'), false)
      return p.js('') + ';\n'
    }

    // statement is one bare statement a model wrote without its <script>.
    statement () {
      const from = this.i
      this.js('\n')
      return this.s.slice(from, this.i)
    }

    markdown () {
      const parts = []
      let text = ''
      let fence = ''
      while (this.i < this.n) {
        const at = this.i
        if (!fence && text && (isBlock(this.s, at) || this.s.startsWith('<script', at) || jsLine.test(this.line(at)) || /^\{[^\n]*$/.test(this.line(at)) && !/\}[^\n]*\S/.test(this.line(at)))) break
        const line = this.line(at)
        const m = /^\s*(```+|~~~+)/.exec(line)
        if (m) fence = fence ? (m[1].startsWith(fence) ? '' : fence) : m[1]
        if (m || fence) {
          text += line + '\n'
          this.i = at + line.length + 1
          continue
        }
        text = this.inline(parts, text, at + line.length)
        text += '\n'
        this.i++
      }
      if (text.trim()) parts.push(JSON.stringify(text))
      return '$put(function(){return h("Markdown",null,' + (parts.join(',') || '""') + ')});\n'
    }

    line (i) {
      const end = this.s.indexOf('\n', i)
      return this.s.slice(i, end < 0 ? this.n : end)
    }

    // inline reads Markdown up to end, taking {expressions} outside code.
    inline (parts, text, end) {
      while (this.i < end) {
        const c = this.s[this.i]
        if (c === '\\' && /[{}]/.test(this.s[this.i + 1] || '')) {
          text += this.s[this.i + 1]
          this.i += 2
        } else if (c === '`') {
          const ticks = /^`+/.exec(this.s.slice(this.i, end))[0]
          const close = this.s.indexOf(ticks, this.i + ticks.length)
          const to = close < 0 || close >= end ? this.i + ticks.length : close + ticks.length
          text += this.s.slice(this.i, to)
          this.i = to
        } else if (c === '{') {
          this.i++
          let code
          try {
            code = this.js('}')
          } catch (e) {
            if (e !== TRUNCATED) throw e
            this.i = this.n
            return text
          }
          if (code.trim()) {
            parts.push(JSON.stringify(text), '(' + code + ')')
            text = ''
          }
          end = Math.max(end, this.i)
        } else {
          text += c
          this.i++
        }
      }
      return text
    }

    // js copies JavaScript, turning the JSX in it into calls, up to the
    // unmatched stop ('}'), the end of a statement ('\n') or the end ('').
    js (stop) {
      const s = this.s
      let out = ''
      let depth = 0
      let op = true // an expression may start here: '<' is a tag, '/' a regexp
      while (this.i < this.n) {
        const c = s[this.i]
        const two = s.substr(this.i, 2)
        if (c === '\n' && stop === '\n' && depth === 0 && !op && !/^\s*[.?:+\-*/&|)]/.test(s.slice(this.i, this.i + 80))) return out
        if (/\s/.test(c)) {
          out += c
          this.i++
        } else if (two === '//') {
          const end = s.indexOf('\n', this.i)
          this.i = end < 0 ? this.n : end
        } else if (two === '/*') {
          const end = s.indexOf('*/', this.i)
          if (end < 0) this.fail('注释没有结束')
          this.i = end + 2
        } else if (c === '"' || c === "'") {
          out += this.quoted(c)
          op = false
        } else if (c === '`') {
          out += this.template()
          op = false
        } else if (c === '/' && op) {
          out += this.regexp()
          op = false
        } else if (op && isTag(s, this.i)) {
          out += this.element()
          op = false
        } else if (/[\w$]/.test(c)) {
          const w = /^[\w$]+/.exec(s.slice(this.i, this.i + 256))[0]
          out += w
          this.i += w.length
          op = OP_WORDS.has(w)
        } else {
          if (c === '}' && stop === '}' && depth === 0) {
            this.i++
            return out
          }
          if ('([{'.includes(c)) depth++
          if (')]}'.includes(c)) depth--
          out += c
          this.i++
          op = c !== ')' && c !== ']' && !(c === '}' && stop === '\n' && depth === 0)
        }
      }
      if (stop === '}') this.fail('{ 没有对应的 }')
      if (stop === '\n' && this.streaming && (depth > 0 || op)) throw TRUNCATED
      return out
    }

    quoted (q) {
      const from = this.i++
      while (this.i < this.n && this.s[this.i] !== q) this.i += this.s[this.i] === '\\' ? 2 : 1
      if (this.i >= this.n) this.fail('字符串没有结束')
      return this.s.slice(from, ++this.i)
    }

    template () {
      let out = '`'
      this.i++
      while (this.i < this.n) {
        const c = this.s[this.i]
        if (c === '`') {
          this.i++
          return out + c
        }
        if (c === '\\') {
          out += this.s.substr(this.i, 2)
          this.i += 2
        } else if (c === '$' && this.s[this.i + 1] === '{') {
          this.i += 2
          out += '${' + this.js('}') + '}'
        } else {
          out += c
          this.i++
        }
      }
      this.fail('模板字符串没有结束')
    }

    regexp () {
      const from = this.i++
      let set = false
      while (this.i < this.n) {
        const c = this.s[this.i]
        if (c === '\n') this.fail('正则没有结束')
        if (c === '/' && !set) break
        if (c === '[') set = true
        if (c === ']') set = false
        this.i += c === '\\' ? 2 : 1
      }
      this.i++
      return this.s.slice(from, this.i)
    }

    space () {
      while (this.i < this.n && /\s/.test(this.s[this.i])) this.i++
      if (this.i >= this.n) this.fail('标签没有写完')
    }

    // element is a JSX element as an h() call. While the reply streams, one
    // whose start tag is complete closes itself where the text ends.
    element () {
      const s = this.s
      const name = /^<([A-Za-z][\w.]*)?/.exec(s.slice(this.i, this.i + 80))[1] || ''
      const line = this.i
      this.i += 1 + name.length
      const props = []
      for (;;) {
        this.space()
        if (s[this.i] === '>') {
          this.i++
          break
        }
        if (s.substr(this.i, 2) === '/>') {
          this.i += 2
          return this.call(name, props, [])
        }
        if (s[this.i] === '{') {
          this.i++
          this.space()
          if (s.substr(this.i, 3) !== '...') this.fail('属性里只能展开对象')
          this.i += 3
          props.push('...(' + this.js('}') + ')')
          continue
        }
        const m = /^[A-Za-z_$][\w$:.-]*/.exec(s.slice(this.i, this.i + 80))
        if (!m) this.fail('<' + name + '> 的属性写法不对')
        this.i += m[0].length
        const key = JSON.stringify(m[0])
        this.space()
        if (s[this.i] !== '=') {
          props.push(key + ':true')
          continue
        }
        this.i++
        this.space()
        const q = s[this.i]
        if (q === '{') {
          this.i++
          props.push(key + ':(' + this.js('}') + ')')
        } else if (q === '"' || q === "'") {
          const end = s.indexOf(q, this.i + 1)
          if (end < 0) this.fail('属性没有写完')
          props.push(key + ':' + JSON.stringify(entities(s.slice(this.i + 1, end))))
          this.i = end + 1
        } else this.fail('属性 ' + m[0] + ' 的值要用引号或花括号')
      }
      const kids = name === 'Markdown' ? this.raw(name) : this.children(name, line)
      return this.call(name, props, kids)
    }

    children (name, line) {
      const s = this.s
      const kids = []
      try {
        while (this.i < this.n) {
          const c = s[this.i]
          if (s.substr(this.i, 2) === '</') {
            const m = /^<\/\s*([\w.]*)\s*>/.exec(s.slice(this.i, this.i + 100))
            if (!m) {
              if (this.streaming) throw TRUNCATED
              this.fail('结束标签写法不对')
            }
            if (m[1] !== name) {
              const was = this.streaming
              this.streaming = false
              try { this.fail('<' + name + '> 被 </' + m[1] + '> 关上了') } finally { this.streaming = was }
            }
            this.i += m[0].length
            return kids
          }
          if (s.startsWith('<!--', this.i)) {
            const end = s.indexOf('-->', this.i)
            if (end < 0) this.fail('注释没有结束')
            this.i = end + 3
          } else if (isTag(s, this.i)) {
            kids.push(this.element())
          } else if (c === '{') {
            this.i++
            const code = this.js('}')
            if (code.trim()) kids.push('(' + code + ')')
          } else {
            const from = this.i++
            while (this.i < this.n && s[this.i] !== '{' && !(s[this.i] === '<' && /[A-Za-z/>!]/.test(s[this.i + 1] || 'a'))) this.i++
            const text = jsxText(s.slice(from, this.i))
            if (text) kids.push(JSON.stringify(text))
          }
        }
      } catch (e) {
        if (e !== TRUNCATED) throw e
      }
      if (!this.streaming) {
        this.i = line
        this.fail('<' + name + '> 没有结束标签')
      }
      this.i = this.n
      return kids
    }

    // raw is the Markdown between <Markdown> tags, its lines kept.
    raw (name) {
      const at = this.s.indexOf('</' + name + '>', this.i)
      if (at < 0 && !this.streaming) this.fail('<' + name + '> 没有结束标签')
      const body = this.s.slice(this.i, at < 0 ? this.n : at).replace(/^[ \t]*\n/, '')
      const pad = (/^[ \t]*/.exec(body) || [''])[0]
      const p = new Parser(body.split('\n').map(l => l.startsWith(pad) ? l.slice(pad.length) : l.trimStart()).join('\n'), this.streaming)
      const parts = []
      const text = p.inline(parts, '', p.n)
      if (text) parts.push(JSON.stringify(text))
      this.i = at < 0 ? this.n : at + name.length + 3
      return parts
    }

    call (name, props, kids) {
      let type = JSON.stringify(name)
      if (!name) type = '$F'
      else if (/^[A-Z]/.test(name) && !BUILTIN.has(name)) {
        type = '(typeof ' + name.split('.')[0] + '==="function"?' + name + ':' + type + ')'
      }
      return 'h(' + [type, props.length ? '{' + props.join(',') + '}' : 'null'].concat(kids).join(',') + ')'
    }
  }

  function entities (s) {
    const named = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: '\u00a0', middot: '·', times: '×', rarr: '→', larr: '←', hellip: '…', mdash: '—' }
    return s.replace(/&(?:#(\d+)|#x([\da-fA-F]+)|(\w+));/g, (all, d, x, w) => {
      const n = d ? +d : x ? parseInt(x, 16) : 0
      return n > 0 && n <= 0x10ffff ? String.fromCodePoint(n) : named[w] || all
    })
  }

  function jsxText (s) {
    if (!s.includes('\n')) return entities(s)
    const lines = s.split('\n')
    return entities(lines.map((l, i) => {
      if (i > 0) l = l.trimStart()
      if (i < lines.length - 1) l = l.trimEnd()
      return l
    }).filter(Boolean).join(' '))
  }

  // ---- numbers ----

  function group (v, min, max) {
    let s = Math.abs(v).toFixed(max)
    if (max > min) s = s.replace(new RegExp('(\\.\\d{' + min + '}\\d*?)0+$'), '$1').replace(/\.$/, '')
    const [a, b] = s.split('.')
    const neg = v < 0 && /[1-9]/.test(s) ? '-' : ''
    return neg + a.replace(/\B(?=(\d{3})+$)/g, ',') + (b ? '.' + b : '')
  }

  function localeNumber (v, o) {
    v = Number(v)
    if (!isFinite(v)) return String(v)
    o = o || {}
    const money = o.style === 'currency'
    const pct = o.style === 'percent'
    const max = Math.min(20, o.maximumFractionDigits ?? Math.max(o.minimumFractionDigits ?? 0, money ? 2 : pct ? 0 : 3))
    const min = Math.min(max, o.minimumFractionDigits ?? (money ? 2 : 0))
    const s = group(pct ? v * 100 : v, min, max)
    if (pct) return s + '%'
    if (!money) return o.useGrouping === false ? s.replace(/,/g, '') : s
    const sign = { CNY: '¥', JPY: '¥', USD: '$', EUR: '€', GBP: '£', HKD: 'HK$' }[o.currency] || (o.currency || '') + ' '
    return s[0] === '-' ? '-' + sign + s.slice(1) : sign + s
  }

  // The desktop's engine has no Intl.
  if (typeof global.Intl === 'undefined') {
    // eslint-disable-next-line no-extend-native
    Number.prototype.toLocaleString = function (_, o) { return localeNumber(this, o) }
    global.Intl = { NumberFormat: function (_, o) { return { format: v => localeNumber(v, o) } } }
  }

  // format is a value as it reads: "int", "fixed:2", "percent:1" (of a
  // ratio), "currency:¥", "compact"; a plain number keeps at most 2 decimals.
  function format (v, spec, unit) {
    if (v === null || v === undefined || v === '') return ''
    let s
    if (typeof v !== 'number') s = String(v)
    else if (!isFinite(v)) return '—'
    else {
      const [kind, arg] = String(spec || '').split(':')
      const n = Math.max(0, Math.min(6, parseInt(arg, 10) || 0))
      if (kind === 'int') s = group(v, 0, 0)
      else if (kind === 'fixed') s = group(v, n, n)
      else if (kind === 'percent') s = group(v * 100, 0, arg ? n : 1) + '%'
      else if (kind === 'currency') {
        s = group(v, 2, 2)
        s = s[0] === '-' ? '-' + (arg || '¥') + s.slice(1) : (arg || '¥') + s
      } else if (kind === 'compact') {
        const a = Math.abs(v)
        s = a >= 1e8 ? group(v / 1e8, 0, 2) + '亿' : a >= 1e4 ? group(v / 1e4, 0, 2) + '万' : group(v, 0, 2)
      } else {
        s = group(v, 0, 2)
        if (Math.abs(v) < 10000) s = s.replace(',', '') // 2026 is a year more often than a sum
      }
    }
    return s + (unit || '')
  }

  // ---- runtime ----

  const Fragment = { fragment: true }
  function h (type, props) {
    const kids = Array.prototype.slice.call(arguments, 2)
    return { $el: true, type, props: props || {}, kids }
  }
  const same = (a, b) => a && b && a.length === b.length && a.every((v, i) => Object.is(v, b[i]))
  const list = v => Array.isArray(v) ? v : []
  const num = v => {
    const n = typeof v === 'string' ? parseFloat(v.replace(/,/g, '')) : Number(v)
    return isFinite(n) ? n : 0
  }

  // What a block's own code finds under these names is nothing.
  const HIDDEN = ['window', 'self', 'globalThis', 'global', 'document', 'top', 'parent', 'frames', 'location', 'navigator',
    'fetch', 'XMLHttpRequest', 'WebSocket', 'EventSource', 'RTCPeerConnection', 'Worker', 'SharedWorker', 'indexedDB',
    'localStorage', 'sessionStorage', 'open', 'postMessage', 'setTimeout', 'setInterval', 'requestAnimationFrame',
    'queueMicrotask', 'Function', 'WebAssembly', 'IntelligentUI']
  const Compile = Function
  // No way back to a function made from text through a value's constructor.
  for (const f of [function () {}, function * () {}, async function () {}]) {
    try { Object.defineProperty(Object.getPrototypeOf(f), 'constructor', { value: undefined, writable: false, configurable: false }) } catch (e) {}
  }

  // One call that fills the memory cannot be interrupted, only refused.
  const bounded = (proto, name, size) => {
    const own = proto[name]
    Object.defineProperty(proto, name, { configurable: false, writable: false, value: function () {
      if (size(this, arguments[0]) > 1e6) throw new RangeError('内容太长')
      return own.apply(this, arguments)
    } })
  }
  bounded(String.prototype, 'repeat', (s, n) => String(s).length * n)
  bounded(String.prototype, 'padStart', (s, n) => n)
  bounded(String.prototype, 'padEnd', (s, n) => n)
  bounded(Array.prototype, 'fill', a => a.length)

  function create () {
    const hooks = new Map() // component path → its hooks in order
    let restored = null
    let body = () => {}
    let streaming = false
    let cur = null
    let dirty = false
    let effects = []
    let handlers = new Map()
    let before = new Map() // the last tree's: a click may be on its way
    let nextID = 1
    let asks = null
    let tree = []

    function hook (make) {
      if (!cur) throw new Error('useState 只能在脚本或组件的最外层调用')
      const i = cur.at++
      if (i >= cur.cells.length) cur.cells.push(make(cur.path, i))
      return cur.cells[i]
    }
    function within (path, fn) {
      const was = cur
      if (!hooks.has(path)) hooks.set(path, [])
      cur = { path, cells: hooks.get(path), at: 0 }
      try { return fn() } finally { cur = was }
    }
    function useReducer (reduce, init, lazy) {
      const cell = hook((path, i) => {
        const kept = restored && restored[path]
        const c = { state: kept && i in kept ? kept[i] : lazy ? lazy(init) : init }
        c.send = a => {
          const v = c.reduce(c.state, a)
          if (!Object.is(v, c.state)) {
            c.state = v
            dirty = true
          }
        }
        return c
      })
      cell.reduce = reduce
      return [cell.state, cell.send]
    }
    const pick = (s, a) => typeof a === 'function' ? a(s) : a
    const api = {
      useReducer,
      useState: init => useReducer(pick, init, v => typeof v === 'function' ? v() : v),
      useRef: init => hook(() => ({ ref: { current: init } })).ref,
      useMemo (fn, deps) {
        const c = hook(() => ({}))
        if (!same(c.deps, deps)) {
          c.value = fn()
          c.deps = deps
        }
        return c.value
      },
      useCallback: (fn, deps) => api.useMemo(() => fn, deps),
      useEffect (fn, deps) {
        const c = hook(() => ({}))
        if (!same(c.deps, deps)) effects.push(fn)
        c.deps = deps
      }
    }
    api.React = Object.assign({ Fragment, createElement: h }, api)

    function ask (text) {
      text = String(text === undefined ? '' : text).trim()
      // Only what the user does may reach their draft.
      if (asks && text && text.length <= 8192) asks.push(text)
    }

    const names = ['h', '$F', '$put', 'ask', 'format', 'React', 'useState', 'useReducer', 'useRef', 'useMemo', 'useCallback', 'useEffect'].concat(HIDDEN)

    function render () {
      for (let round = 0; ; round++) {
        if (round > 20) throw new Error('状态一直在变，停不下来')
        dirty = false
        effects = []
        before = handlers
        handlers = new Map()
        const out = []
        let error = ''
        const count = { n: 0 }
        within('', () => body(h, Fragment, fn => {
          try {
            resolve(fn(), String(out.length), out, count, 0)
            out.length = out.length + 0
          } catch (e) {
            error = error || message(e)
          }
        }, ask, format, api.React, api.useState, api.useReducer, api.useRef, api.useMemo, api.useCallback, api.useEffect))
        for (const fn of effects) fn()
        if (dirty) continue
        tree = out
        return error
      }
    }

    function resolve (v, path, out, count, depth) {
      if (v === null || v === undefined || typeof v === 'boolean') return
      if (depth > MAX_DEPTH || ++count.n > MAX_NODES) throw new Error('界面太大了')
      if (Array.isArray(v)) {
        v.forEach((k, i) => resolve(k, path + ':' + i, out, count, depth + 1))
        return
      }
      if (!v.$el) {
        if (typeof v === 'function') return
        const text = typeof v === 'object' ? '' : typeof v === 'number' ? format(v) : String(v)
        if (text.trim()) out.push({ t: 'Text', k: path, p: { text } })
        return
      }
      const props = v.props
      if (props.key !== undefined && props.key !== null) path = path.replace(/:\d+$/, '') + ':#' + props.key
      const kids = v.kids.length ? v.kids : [].concat(props.children === undefined ? [] : props.children)
      if (v.type === Fragment) return resolve(kids, path, out, count, depth + 1)
      if (typeof v.type === 'function') {
        const el = within(path + '/' + (v.type.name || 'fn'), () => v.type(Object.assign({}, props, { children: kids })))
        return resolve(el, path + '/', out, count, depth + 1)
      }
      let type = v.type
      let base = null
      if (!BUILTIN.has(type)) {
        const a = ALIAS[type]
        if (!a) throw new Error('没有 <' + type + '> 这个组件')
        type = a[0]
        base = a[1]
      }
      const p = {}
      for (const src of [base, props]) {
        for (const key in src) {
          if (key === 'key' || key === 'children') continue
          const val = src[key]
          if (typeof val === 'function') {
            if (/^on[A-Z]/.test(key)) {
              handlers.set(nextID, val)
              p[key] = nextID++
            }
          } else {
            const c = plain(val, 0)
            if (c !== undefined) p[key] = c
          }
        }
      }
      const node = { t: type, k: path, p }
      if (type === 'Svg') svg(p, kids)
      else if (type === 'Markdown') p.text = [].concat(p.text || [], kids).map(flat).join('')
      else if (TEXTY.has(type) || (type === 'Callout' && !kids.some(k => k && k.$el && !INLINE[k.type]))) texts(p, kids)
      else {
        const c = []
        kids.forEach((k, i) => resolve(k, path + ':' + i, c, count, depth + 1))
        if (c.length) node.c = c
      }
      if (NORMAL[type]) NORMAL[type](p, node)
      out.push(node)
    }

    function message (e) {
      return e && e.message ? String(e.message) : String(e)
    }

    function step (fn) {
      asks = null
      let error = ''
      try {
        error = fn() || ''
      } catch (e) {
        error = message(e)
      }
      return JSON.stringify({ tree, error })
    }

    return {
      // update compiles what has arrived. A program that does not hold yet
      // leaves the last tree on screen.
      update (src, live) {
        return step(() => {
          if (src.length > MAX_SOURCE) throw new Error('内容太长')
          const was = body
          const kept = tree
          // The closing fence arrives a character at a time, first as text.
          const p = new Parser(src.replace(/\r\n?/g, '\n').replace(live ? /\n[`~]+\s*$/ : /$^/, '\n'), !!live)
          try {
            body = Compile.apply(null, names.concat('"use strict";\n' + p.document()))
            streaming = !!live
            const error = render()
            if (streaming && error && tree.length < kept.length) tree = kept
            if (!streaming) restored = null
            return streaming ? '' : error
          } catch (e) {
            if (!live) throw e
            body = was
            tree = kept
            return ''
          }
        })
      },
      invoke (id, args) {
        const asked = []
        const res = JSON.parse(step(() => {
          const fn = handlers.get(id) || before.get(id)
          if (!fn) return ''
          asks = asked
          try { fn.apply(null, args) } finally { asks = null }
          return dirty ? render() : ''
        }))
        if (asked.length) res.ask = asked.join('\n')
        return JSON.stringify(res)
      },
      snapshot () {
        const out = {}
        hooks.forEach((cells, path) => {
          cells.forEach((c, i) => {
            if (!('state' in c)) return
            try {
              if (JSON.stringify(c.state) !== undefined) (out[path] = out[path] || {})[i] = c.state
            } catch (e) {}
          })
        })
        return JSON.stringify(out)
      },
      restore (state) { restored = state }
    }
  }

  // plain is a property as data; elements in it read as their text.
  function plain (v, depth) {
    if (v === null || v === undefined) return undefined
    if (typeof v === 'number') return isFinite(v) ? v : undefined
    if (typeof v === 'string' || typeof v === 'boolean') return v
    if (typeof v !== 'object' || depth > 6) return undefined
    if (v.$el) return flat(v)
    if (v instanceof Date) return v.toISOString()
    if (Array.isArray(v)) return v.slice(0, 1000).map(x => plain(x, depth + 1)).map(x => x === undefined ? null : x)
    const out = {}
    for (const k in v) {
      const x = plain(v[k], depth + 1)
      if (x !== undefined) out[k] = x
    }
    return out
  }

  function flat (v) {
    if (v === null || v === undefined || typeof v === 'boolean' || typeof v === 'function') return ''
    if (Array.isArray(v)) return v.map(flat).join('')
    if (typeof v === 'number') return format(v)
    if (!v.$el) return typeof v === 'object' ? '' : String(v)
    if (v.type === 'br') return '\n'
    if (typeof v.type === 'function') return ''
    return flat(v.kids.length ? v.kids : v.props.children)
  }

  // texts sets a node's words, and their runs when some are bold, italic or code.
  function texts (p, kids) {
    const runs = []
    const walk = (v, style) => {
      if (Array.isArray(v)) return v.forEach(k => walk(k, style))
      if (v && v.$el && typeof v.type !== 'function' && v.type !== 'br') {
        const s = INLINE[v.type] || (v.props.bold ? 'b' : '')
        return walk(v.kids, s && !style.includes(s) ? style + s : style)
      }
      const text = flat(v)
      const last = runs[runs.length - 1]
      if (!text) return
      if (last && last.y === style) last.s += text
      else runs.push({ s: text, y: style })
    }
    walk(kids, '')
    // Markdown's bold and code are written here by habit too.
    for (let i = 0; i < runs.length; i++) {
      const r = runs[i]
      const m = /\*\*(\S(?:[^*]*\S)?)\*\*|`([^`\n]+)`/.exec(r.y.includes('c') ? '' : r.s)
      if (!m) continue
      const mark = m[1] === undefined ? 'c' : 'b'
      const cut = [{ s: r.s.slice(0, m.index), y: r.y }, { s: m[1] || m[2], y: r.y.includes(mark) ? r.y : r.y + mark }, { s: r.s.slice(m.index + m[0].length), y: r.y }]
      runs.splice(i, 1, ...cut.filter(x => x.s))
    }
    if (runs.length) p.text = runs.map(r => r.s).join('')
    else p.text = p.text === undefined ? '' : String(p.text)
    if (runs.some(r => r.y)) p.runs = runs
  }

  const label = p => {
    if (p.label === undefined) p.label = p.text === undefined ? p.title : p.text
    if (p.label !== undefined) p.label = String(p.label)
  }
  const options = p => {
    label(p)
    p.options = list(p.options).map(o => {
      if (o === null || typeof o !== 'object') return { value: o, label: String(o) }
      return { value: o.value === undefined ? o.label : o.value, label: String(o.label === undefined ? o.value : o.label) }
    })
    p.at = p.options.findIndex(o => o.value === p.value || String(o.value) === String(p.value))
  }
  const range = p => {
    label(p)
    p.min = num(p.min)
    p.max = p.max === undefined ? 100 : num(p.max)
    if (p.max <= p.min) p.max = p.min + 1
    p.value = p.value === undefined ? p.min : num(p.value)
    p.shown = format(p.value, p.format, p.unit)
  }
  const NORMAL = {
    Card (p) { if (p.title !== undefined) p.title = String(p.title) },
    Callout (p) { if (p.title !== undefined) p.title = String(p.title) },
    Button (p) { if (!p.text) p.text = String(p.label === undefined ? '' : p.label) },
    Badge (p) { if (!p.text) p.text = String(p.label === undefined ? '' : p.label) },
    Metric (p) {
      label(p)
      p.shown = format(p.value, p.format, p.unit)
      if (p.delta !== undefined) p.delta = typeof p.delta === 'number' && p.delta > 0 ? '+' + format(p.delta) : format(p.delta)
    },
    Progress (p) {
      const own = p.format || p.unit
      const whole = p.max === undefined
      range(p)
      if (!own && whole) p.shown = format(p.value, 'int') + '%'
    },
    Slider: range,
    NumberInput (p) {
      label(p)
      p.min = p.min === undefined ? -1e12 : num(p.min)
      p.max = p.max === undefined ? 1e12 : num(p.max)
      p.step = num(p.step) || 1
      p.value = num(p.value)
    },
    Input (p) {
      label(p)
      p.value = p.value === undefined ? '' : String(p.value)
    },
    Toggle (p) {
      label(p)
      p.checked = !!(p.checked === undefined ? p.value : p.checked)
    },
    Checkbox (p) { NORMAL.Toggle(p) },
    Select: options,
    Segmented: options,
    Tab: label,
    Details (p) {
      p.title = String(p.title === undefined ? p.label === undefined ? '' : p.label : p.title)
      p.open = !!p.open
    },
    Tabs (p, node) { node.c = list(node.c).filter(c => c.t === 'Tab') },
    Timeline (p) {
      p.items = list(p.items || p.steps).filter(Boolean).map(it => typeof it === 'object'
        ? { title: String(it.title === undefined ? it.label === undefined ? '' : it.label : it.title), time: format(it.time), text: format(it.text === undefined ? it.description : it.text), tone: it.tone }
        : { title: String(it) })
    },
    Table (p) {
      const rows = list(p.rows || p.data).filter(Boolean)
      let cols = list(p.columns)
      if (!cols.length && rows.length && !Array.isArray(rows[0])) cols = Object.keys(rows[0])
      const right = i => rows.length > 0 && rows.every(r => typeof cell(r, i) === 'number')
      const cell = (r, i) => {
        const c = cols[i]
        const v = Array.isArray(r) ? r[i] : r[c && typeof c === 'object' ? c.key : c]
        return v === undefined ? null : v
      }
      if (!cols.length && rows.length) cols = rows[0].map(() => '')
      p.rows = rows.slice(0, 500).map(r => cols.map((c, i) => {
        const v = cell(r, i)
        return { v, s: v === true ? '✓' : v === false ? '—' : format(v, c && c.format, c && c.unit) }
      }))
      p.columns = cols.map((c, i) => {
        c = c && typeof c === 'object' ? c : { label: String(c) }
        return { label: String(c.label === undefined ? c.key : c.label), align: c.align || (right(i) ? 'right' : 'left') }
      })
      delete p.data
    },
    Chart (p) {
      const kinds = { horizontal: 'hbar', doughnut: 'donut', column: 'bar' }
      p.type = kinds[p.type] || p.type || p.kind || 'bar'
      if (!['bar', 'hbar', 'line', 'area', 'pie', 'donut'].includes(p.type)) throw new Error('没有 ' + p.type + ' 这种图表')
      const data = list(p.data)
      let labels = list(p.labels)
      let series = list(p.series)
      if (data.length && typeof data[0] === 'object' && data[0]) {
        labels = data.map(d => d.label === undefined ? d.name : d.label)
        series = [{ name: p.title, values: data.map(d => d.value), tones: data.map(d => d.tone) }]
      } else if (!series.length) series = [{ name: p.title, values: data.length ? data : list(p.values) }]
      series = series.slice(0, 8).map(s => {
        const values = list(s && (s.values || s.data)).slice(0, 200).map(num)
        return { name: String((s && s.name) || ''), tone: s && s.tone, tones: (s && s.tones) || undefined, values, shown: values.map(v => format(v, p.format, p.unit)) }
      })
      const n = series.reduce((m, s) => Math.max(m, s.values.length), 0)
      p.labels = Array.from({ length: n }, (_, i) => labels[i] === undefined || labels[i] === null ? String(i + 1) : String(labels[i]))
      p.series = series
      delete p.data
      delete p.values
    }
  }

  // svg writes the drawing out again with only shapes and paint in it, and
  // lists its words for a host whose SVG has no text.
  function svg (p, kids) {
    const words = []
    const esc = s => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;')
    const attrs = props => {
      const flatProps = Object.assign({}, props, typeof props.style === 'object' ? props.style : null)
      let out = ''
      for (const k in flatProps) {
        const v = flatProps[k]
        if ((typeof v !== 'string' && typeof v !== 'number') || /^(on|style$|key$|class|href|xlink)/i.test(k)) continue
        if (/url\(\s*['"]?(?!#)/i.test(String(v))) continue
        const name = SVG_CAMEL.has(k) ? k : k.replace(/[A-Z]/g, c => '-' + c.toLowerCase())
        if (/^[a-zA-Z][\w-]*$/.test(name)) out += ' ' + name + '="' + esc(v) + '"'
      }
      return out
    }
    const walk = (v, at, depth) => {
      if (v === null || v === undefined || typeof v === 'boolean' || depth > MAX_DEPTH) return ''
      if (Array.isArray(v)) return v.map(k => walk(k, at, depth + 1)).join('')
      if (!v.$el) return ''
      if (v.type === Fragment) return walk(v.kids, at, depth + 1)
      if (typeof v.type === 'function') return walk(v.type(Object.assign({}, v.props, { children: v.kids })), at, depth + 1)
      if (!SVG_TAGS.has(v.type)) return ''
      const q = v.props
      const here = Object.assign({}, at)
      const m = /translate\(\s*(-?[\d.]+)(?:[\s,]+(-?[\d.]+))?\s*\)/.exec(q.transform || '')
      if (m) {
        here.x += +m[1]
        here.y += +(m[2] || 0)
      }
      for (const [k, d] of [['fill', 'fill'], ['fontSize', 'font-size'], ['textAnchor', 'text-anchor'], ['fontWeight', 'font-weight'], ['dominantBaseline', 'dominant-baseline']]) {
        const val = q[k] === undefined ? q[d] : q[k]
        if (val !== undefined) here[k] = val
      }
      if (v.type === 'text') {
        const s = flat(v.kids)
        if (s && words.length < 400) {
          words.push({ s, x: here.x + num(q.x) + num(q.dx), y: here.y + num(q.y) + num(q.dy), size: num(here.fontSize) || 12, anchor: here.textAnchor, fill: here.fill, bold: /bold|[6-9]00/.test(String(here.fontWeight || '')), middle: /middle|central/.test(String(here.dominantBaseline || '')) })
        }
        return '<text' + attrs(q) + '>' + esc(s) + '</text>'
      }
      return '<' + v.type + attrs(q) + '>' + walk(v.kids, here, depth + 1) + '</' + v.type + '>'
    }
    const box = String(p.viewBox || [0, 0, num(p.width) || 400, num(p.height) || 240].join(' ')).trim().split(/[\s,]+/).map(num)
    if (box.length !== 4 || box[2] <= 0 || box[3] <= 0) throw new Error('Svg 的 viewBox 不对')
    p.box = box
    const inner = walk(kids, { x: 0, y: 0 }, 0)
    p.markup = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="' + box.join(' ') + '" width="' + box[2] + '" height="' + box[3] + '"' +
      attrs({ fill: p.fill, stroke: p.stroke, strokeWidth: p.strokeWidth }) + '>' + inner + '</svg>'
    p.words = words
  }

  global.IntelligentUI = { create }
})(typeof globalThis === 'undefined' ? this : globalThis)
