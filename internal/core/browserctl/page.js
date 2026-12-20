// Evaluated as an expression in one WebView. References belong to the
// document, never to a selector that could silently match a replacement.
async (op, q, files, expectedURL) => {
  if (expectedURL && location.href !== new URL(expectedURL).href) throw Error('页面已变化，当前网址是 ' + location.href.slice(0, 1024))
  const state = window[Symbol.for('alcove.browser.refs')] ??= {
    ids: new WeakMap(), refs: new Map(), next: Math.floor(Math.random() * 1e9)
  }
  // A password is the user's, also once the page shows it in the clear:
  // a field that ever was a password's stays one.
  const secrets = window[Symbol.for('alcove.browser.secrets')] ??= new WeakSet()
  const secret = e => {
    if (e.type === 'password' || /\b(current|new)-password\b/i.test(e.getAttribute?.('autocomplete')) || e.shadowRoot?.querySelector('input[type=password]')) secrets.add(e)
    return secrets.has(e)
  }
  const hidden = [...document.querySelectorAll('input')].filter(secret)
  let target = q.element || q.selector
  const visible = el => {
    if (!el?.isConnected || el.closest('[hidden],[inert],[aria-hidden=true]')) return false
    const style = getComputedStyle(el)
    return style.visibility === 'visible' && style.display !== 'none' && +style.opacity !== 0 && el.getClientRects().length > 0
  }
  function lookup (s) {
    if (!s) return []
    const ref = /^(?:@|ref=)?(e\d+)$/.exec(s)
    if (ref) {
      const el = state.refs.get(ref[1])
      if (!el?.isConnected) throw Error('元素引用已失效，请重新获取快照')
      return [el]
    }
    // Matching on the value would guess it bit by bit.
    if (hidden.some(e => e.hasAttribute('value')) && /value|\\|@\s*(\*|node)|attribute\s*::/i.test(s)) throw Error('页面有密码框，选择器不能按 value 匹配')
    if (/^(xpath=|\/\/|\.\/\/|\(\/\/)/.test(s)) {
      const nodes = document.evaluate(s.replace(/^xpath=/, ''), document, null, XPathResult.ORDERED_NODE_SNAPSHOT_TYPE)
      return Array.from({length: nodes.snapshotLength}, (_, i) => nodes.snapshotItem(i)).filter(n => n.nodeType === 1)
    }
    return [...document.querySelectorAll(s.replace(/^css=/, ''))]
  }
  let nodes
  try { nodes = lookup(target) } catch (err) {
    if (op === 'wait' && /^(?:@|ref=)?e\d+$/.test(target)) nodes = []
    else throw err
  }
  const normalize = str => (str || '').replace(/\s+/g, ' ').trim().slice(0, 500)
  const roles = {A:'link', BUTTON:'button', TEXTAREA:'textbox', SELECT:'combobox', OPTION:'option',
    IMG:'img', NAV:'navigation', MAIN:'main', HEADER:'banner', FOOTER:'contentinfo', FORM:'form',
    UL:'list', OL:'list', LI:'listitem', TABLE:'table', TR:'row', TH:'columnheader', TD:'cell',
    SUMMARY:'button', DIALOG:'dialog', ARTICLE:'article', ASIDE:'complementary', PROGRESS:'progressbar'}
  const inputRoles = {checkbox:'checkbox',radio:'radio',button:'button',submit:'button',reset:'button',
    range:'slider',number:'spinbutton',search:'searchbox',file:'button'}
  const roleOf = e => e.getAttribute('role') || (/^H[1-6]$/.test(e.tagName) ? 'heading' : e.tagName === 'INPUT' ? inputRoles[e.type] || 'textbox' : roles[e.tagName])
  const nameOf = (e, role, content) => {
    const named = e.getAttribute('aria-labelledby')?.split(/\s+/).map(id => document.getElementById(id)?.textContent).join(' ')
    return normalize(named || e.getAttribute('aria-label') || e.labels?.[0]?.innerText || e.alt ||
      (e.tagName === 'INPUT' && role === 'button' && e.type !== 'file' && !secret(e) ? e.value : '') ||
      (content && e.tagName !== 'SELECT' ? e.innerText : '') || e.placeholder || e.title)
  }
  if (op === 'find') {
    const want = normalize(q.value).toLowerCase()
    const has = s => normalize(s).toLowerCase().includes(want)
    const all = [...document.querySelectorAll('body *')]
    const by = {
      role: () => all.filter(e => roleOf(e) === q.value && (!q.name || nameOf(e, q.value, true).toLowerCase().includes(normalize(q.name).toLowerCase()))),
      // The innermost element with the text: its ancestors have it too.
      text: () => all.filter(e => !e.matches('script,style,template,noscript') && has(e.innerText) && ![...e.children].some(c => has(c.innerText))),
      label: () => all.filter(e => [...(e.labels || [])].some(l => has(l.innerText)) || has(e.getAttribute('aria-label'))),
      placeholder: () => all.filter(e => has(e.placeholder)),
      alt: () => all.filter(e => has(e.getAttribute('alt'))),
      title: () => all.filter(e => has(e.getAttribute('title'))),
      testid: () => all.filter(e => e.getAttribute('data-testid') === q.value)
    }
    nodes = by[q.locator]()
    nodes = nodes.filter(visible)
    target = q.value
    op = q.action
    q = {value: q.text, aim: q.aim}
    if (op === 'text') { op = 'get'; q = {what: 'text'} }
  }
  const el = nodes[0]
  const body = document.body || document.documentElement
  if (op === 'wait') {
    if (target && nodes.some(visible) === (q.state === 'hidden')) return false
    if (q.text && !body?.innerText.includes(q.text)) return false
    if (q.url) {
      const parts = q.url.split(/\*+/)
      let pos = 0
      for (const part of parts) {
        const i = location.href.indexOf(part, pos)
        if (i < 0) return false
        pos = i + part.length
      }
    }
    if (q.load === 'domcontentloaded' && document.readyState === 'loading') return false
    if (q.load === 'load' && document.readyState !== 'complete') return false
    if (q.load === 'networkidle') {
      const last = performance.getEntriesByType('resource').at(-1)
      const log = window[Symbol.for('alcove.browser.log')]
      if (document.readyState !== 'complete' || log?.pending || performance.now() - Math.max(last?.responseEnd || 0, log?.last || 0) < 500) return false
    }
    return true
  }
  if (op === 'get' && q.what === 'count') return {count: nodes.length}
  if (op === 'is' && q.what === 'visible') return {visible: nodes.some(visible)}
  if (target && !el) throw Error('没有找到匹配的元素')
  const disabled = e => e.matches(':disabled,[aria-disabled=true]') || !!e.closest('[inert]')
  if (op === 'snapshot' || op === 'annotate') {
    const annotations = []
    const interactive = new Set('button link textbox searchbox checkbox radio slider spinbutton switch combobox listbox option menuitem menuitemcheckbox menuitemradio tab treeitem'.split(' '))
    const refs = new Map(), lines = []
    let walked = 0, truncated = false
    function walk (e, level, depth) {
      if (truncated || !e || depth > 100 || level > (q.depth ?? 100)) return
      if (++walked > 12000 || lines.length >= 2000) { truncated = true; return }
      if (e.nodeType === 3) {
        const text = normalize(e.data)
        if (!q.interactive && text) lines.push('  '.repeat(level) + '- text: ' + text)
        return
      }
      if (e.nodeType !== 1 || e.matches('script,style,template,noscript,[hidden],[inert],[aria-hidden=true],input[type=hidden]')) return
      const style = getComputedStyle(e)
      if (style.display === 'none' || style.visibility === 'hidden' || +style.opacity === 0) return
      const tag = e.tagName
      const heading = /^H[1-6]$/.test(tag)
      let role = roleOf(e)
      const active = interactive.has(role) || e.tabIndex >= 0 || !!e.onclick || e.hasAttribute('contenteditable') || style.cursor === 'pointer' && e.parentElement && getComputedStyle(e.parentElement).cursor !== 'pointer'
      if (!role && active) role = e.isContentEditable ? 'textbox' : 'button'
      const leaf = active || heading
      const label = nameOf(e, role, leaf)
      const show = q.interactive ? active : role || label || (!q.compact && e === body)
      if (show) {
        let line = '  '.repeat(level) + '- ' + (role || 'group') + (label ? ' ' + JSON.stringify(label) : '')
        if (active || role && !q.interactive) {
          if (!state.ids.has(e)) state.ids.set(e, 'e' + (++state.next))
          const id = state.ids.get(e)
          refs.set(id, e)
          if (op === 'annotate' && active && annotations.length < 100) {
            const {x,y,width,height} = e.getBoundingClientRect()
            if (width > 0 && height > 0 && x < innerWidth && y < innerHeight && x+width > 0 && y+height > 0) {
              annotations.push({ref:id, number:annotations.length+1, role, name:label, box:{x,y,width,height}})
            }
          }
          line += ' [ref=' + id + ']'
        }
        if (heading) line += ' [level=' + tag[1] + ']'
        if (disabled(e)) line += ' [disabled]'
        if (e.checked || e.getAttribute('aria-checked') === 'true') line += ' [checked]'
        if (e.selected || e.getAttribute('aria-selected') === 'true') line += ' [selected]'
        // What a field holds now, never a password's.
        if (['textbox','searchbox','combobox','spinbutton','slider'].includes(role) && !secret(e)) {
          const value = normalize(tag === 'SELECT' ? e.selectedOptions[0]?.text : e.value)
          if (value) line += ' [value=' + JSON.stringify(value) + ']'
        }
        if (q.urls && tag === 'A' && e.href) line += ' ' + String(e.href).slice(0, 1024)
        lines.push(line)
      }
      for (const child of (e.shadowRoot || e).childNodes) {
        if (truncated) break
        if (child.nodeType === 3 && leaf && label && normalize(e.innerText) === label) continue
        walk(child, level + (show ? 1 : 0), depth + 1)
      }
    }
    walk(el || body, 0, 0)
    state.refs = refs
    if (op === 'annotate') return annotations
    const signature = JSON.stringify([location.href, q.selector, q.depth, q.interactive, q.compact, q.urls])
    const old = state.baseline
    state.baseline = {signature, lines}
    const meta = {url:location.href, title:document.title, truncated}
    if (q.delta && old?.signature === signature) {
      const prev = old.lines
      let start = 0, end = 0
      while (start < lines.length && lines[start] === prev[start]) start++
      if (start === lines.length && start === prev.length) return {...meta, kind:'unchanged'}
      while (end < Math.min(prev.length, lines.length) - start && prev.at(-1-end) === lines.at(-1-end)) end++
      if (start + end > Math.max(prev.length, lines.length) / 2) {
        return {...meta, kind:'delta', treeChange:{start, deleteCount:prev.length-start-end, lines:lines.slice(start, lines.length-end)}}
      }
    }
    return {...meta, kind:'full', tree:lines.join('\n')}
  }
  if (op === 'get') {
    if (q.what === 'url') return {url:location.href}
    if (q.what === 'title') return {title:document.title}
    const e = el || body
    const withheld = '密码框的内容不提供给 Agent，请让用户自己核对'
    const markup = e => {
      if (!hidden.some(s => s.hasAttribute('value') && e.contains(s))) return e.innerHTML
      // Copied into a document without a window, where nothing of it runs.
      const copy = document.implementation.createHTMLDocument('').importNode(e, true)
      const from = e.querySelectorAll('*')
      copy.querySelectorAll('*').forEach((c, i) => { if (secrets.has(from[i])) c.removeAttribute('value') })
      return copy.innerHTML
    }
    switch (q.what) {
      case 'text': { const text = e.innerText ?? e.textContent; return {text:text.slice(0, 500000), truncated:text.length > 500000} }
      case 'html': { const html = markup(e); return {html:html.slice(0, 500000), truncated:html.length > 500000} }
      case 'attr':
        if (q.name.toLowerCase() === 'value' && secret(e)) throw Error(withheld)
        return {attr:e.getAttribute(q.name)}
      case 'value':
        if (secret(e)) throw Error(withheld)
        return {value:e.value ?? e.textContent}
      case 'box': return {box:e.getBoundingClientRect().toJSON()}
    }
  }
  if (op === 'is') return {[q.what]: q.what === 'enabled' ? !disabled(el) : !!el.checked || el.getAttribute('aria-checked') === 'true'}
  if (op.startsWith('storage_')) {
    const store = op.startsWith('storage_local_') ? localStorage : sessionStorage
    if (op.endsWith('_get')) return {value:store.getItem(q.key)}
    if (op.endsWith('_set')) store.setItem(q.key, q.value)
    else store.clear()
    return {ok:true}
  }
  if (op === 'scroll') {
    const n = q.amount ?? 500
    window.scrollBy({left:({left:-n,right:n})[q.direction] || 0, top:({up:-n,down:n})[q.direction] || 0, behavior:'instant'})
    return {x:scrollX,y:scrollY}
  }
  if (q.aim && /^(mouse_|key|type|insert|drag)/.test(op)) return aim()
  if (op.startsWith('mouse_')) return mouse()
  if (op === 'drag') return drag()
  if (op === 'highlight') {
    el.scrollIntoView({block:'center',inline:'nearest',behavior:'instant'})
    // An animation leaves the element's own style and the page's DOM alone.
    const ring = {outline:'3px solid #d9365e', outlineOffset:'2px'}
    el.animate([ring, ring], {duration:4000})
    return {ok:true}
  }
  if (el) {
    if (disabled(el) && !['scrollintoview','hover'].includes(op)) throw Error('元素已禁用')
    if (op !== 'upload' && !visible(el)) throw Error('元素不可见')
    el.scrollIntoView({block:'nearest',inline:'nearest',behavior:'instant'})
  }
  if (q.aim) return aim()
  const inputEvents = e => {
    e.dispatchEvent(new Event('input',{bubbles:true,composed:true}))
    e.dispatchEvent(new Event('change',{bubbles:true}))
  }
  if (op === 'upload') {
    let field = el.control || el
    if (!field.matches('input[type=file]')) {
      field = null
      const intercept = event => {
        if (event.target.matches?.('input[type=file]')) { event.preventDefault(); field = event.target }
      }
      document.addEventListener('click', intercept, true)
      try { el.click() } finally { document.removeEventListener('click', intercept, true) }
    }
    if (!field || disabled(field) || !field.multiple && files.length > 1) throw Error('请指定可接收这些文件的文件输入框')
    const dt = new DataTransfer()
    for (const f of files) dt.items.add(new File([Uint8Array.from(atob(f.data), c => c.charCodeAt(0))], f.name, {type:f.type}))
    field.files = dt.files
    inputEvents(field)
    return {uploaded:dt.files.length}
  }
  if (op === 'fill' || op === 'clear') {
    const text = op === 'clear' ? '' : q.value
    el.focus()
    if (el.readOnly || el.type === 'file') throw Error('不能填写此元素')
    if (el.isContentEditable) el.textContent = text
    else {
      const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
      Object.getOwnPropertyDescriptor(proto, 'value').set.call(el, text)
      if (el.value !== text) throw Error('输入值不符合控件要求')
    }
    inputEvents(el)
  }
  if (op === 'select') {
    const option = [...(el.options || [])].find(o => o.value === q.value) || [...(el.options || [])].find(o => normalize(o.label) === normalize(q.value))
    if (!option || disabled(option)) throw Error('没有可选的匹配项')
    el.value = option.value
    inputEvents(el)
  }
  if (op === 'focus') el.focus()
  if (op === 'select_all') { el.focus(); el.select ? el.select() : getSelection().selectAllChildren(el) }
  if (op === 'check' || op === 'uncheck') {
    const want = op === 'check'
    const checked = () => el.checked ?? (el.getAttribute('aria-checked') === 'true')
    if (!el.matches('input[type=checkbox],input[type=radio],[role=checkbox],[role=radio],[role=switch]')) throw Error('需要复选框或单选按钮')
    if (checked() !== want) el.click()
    if (checked() !== want) throw Error('选中状态未改变')
  }
  if (['click','dblclick','hover'].includes(op)) {
    const box = el.getBoundingClientRect()
    const fire = (type, detail=0) => {
      const EventClass = type.startsWith('pointer') && window.PointerEvent || MouseEvent
      return el.dispatchEvent(new EventClass(type,{view:window,detail,bubbles:!type.endsWith('enter'),cancelable:true,composed:true,
        pointerType:'mouse',isPrimary:true,buttons:type.endsWith('down')?1:0,clientX:box.x+box.width/2,clientY:box.y+box.height/2}))
    }
    for (const type of ['pointerover','mouseover','pointerenter','mouseenter','pointermove','mousemove']) fire(type)
    for (let i=1; i <= (op === 'dblclick' ? 2 : op === 'click' ? 1 : 0); i++) {
      if (fire('pointerdown',i) && fire('mousedown',i)) el.focus()
      fire('pointerup',i); fire('mouseup',i); fire('click',i)
    }
    if (op === 'dblclick') fire('dblclick',2)
  }
  // Where real input for this command goes, or why it has to be a script's.
  function aim () {
    const off = why => ({native:false, op, why})
    // These open a window of the system's under a real click or key.
    const picker = e => !!e?.closest?.('select,input[type=file],input[type=date],input[type=time],input[type=datetime-local],input[type=month],input[type=week],input[type=color]')
    const draggable = e => !!e?.closest?.('[draggable=true],a[href],img')
    const drawn = (x, y) => {
      const v = window.visualViewport
      return v ? [(x - v.offsetLeft) * v.scale, (y - v.offsetTop) * v.scale] : [x, y]
    }
    const go = (x, y, e) => { const [a, b] = drawn(x, y); return {native:true, op, x:a, y:b, frame:/^I?FRAME$/.test(e?.tagName)} }
    const deep = (x, y) => { try { return at(x, y) } catch { return null } }
    if (/^(key|type|insert)/.test(op)) {
      let e = document.activeElement
      while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement
      if (picker(e)) return off('picker')
      const field = e && (e.isContentEditable || /^(INPUT|TEXTAREA|I?FRAME)$/.test(e.tagName) && !e.readOnly && !disabled(e))
      if (op === 'inserttext' && !field) return off('field')
      return {native:true, op, frame:/^I?FRAME$/.test(e?.tagName)}
    }
    if (op.startsWith('mouse_')) {
      const held = state.mouse ??= {x:innerWidth/2, y:innerHeight/2, buttons:0, down:null}
      if (held.buttons && !held.native) return off('held')
      const x = q.x ?? held.x, y = q.y ?? held.y
      const e = at(x, y)
      const press = op === 'mouse_down' || op === 'mouse_click'
      if (press && q.button !== 'right' && picker(e)) return off('picker')
      if (op === 'mouse_down' && draggable(e)) return off('drag')
      held.x = x; held.y = y
      const mask = {left:1,right:2,middle:4,back:8,forward:16}[q.button || 'left']
      if (op === 'mouse_down') { held.buttons |= mask; held.native = true }
      if (op === 'mouse_up') { held.buttons &= ~mask; held.native = !!held.buttons }
      return go(x, y, e)
    }
    const owns = (e, hit) => {
      for (let n = hit; n; n = n.parentNode || n.host) if (n === e) return true
      return e.control ? e.control === hit : !!hit?.closest?.('label') && hit.closest('label').control === e
    }
    // The middle of the element, or another point of it that nothing covers.
    const spot = e => {
      for (const r of [e.getBoundingClientRect(), ...[...e.getClientRects()].slice(0, 5)]) {
        for (const [fx, fy] of [[.5,.5],[.25,.5],[.75,.5],[.5,.25],[.5,.75],[.1,.1],[.9,.9]]) {
          const x = r.x + r.width * fx, y = r.y + r.height * fy
          if (owns(e, deep(x, y))) return [x, y]
        }
      }
      return null
    }
    if (op === 'drag') {
      const [from, to] = [q.from, q.to].map(s => { const e = lookup(s)[0]; if (!visible(e)) throw Error('没有找到可见的拖放元素'); return e })
      if (draggable(from)) return off('drag')
      from.scrollIntoView({block:'nearest',behavior:'instant'})
      const a = spot(from), b = spot(to)
      if (!a || !b) return off('covered')
      const start = go(...a, from), end = go(...b, to)
      return {...start, toX:end.x, toY:end.y}
    }
    if (op === 'check' || op === 'uncheck') {
      if (!el.matches('input[type=checkbox],input[type=radio],[role=checkbox],[role=radio],[role=switch]')) throw Error('需要复选框或单选按钮')
      if ((el.checked ?? (el.getAttribute('aria-checked') === 'true')) === (op === 'check')) return {native:true, op, skip:true}
    }
    if (op !== 'hover' && picker(el.control || el)) return off('picker')
    const p = spot(el)
    return p ? go(...p, el) : off('covered')
  }
  // One event of the mouse at a viewport point, on the element there.
  function pointer (e, type, x, y, extra) {
    const EventClass = type === 'wheel' ? WheelEvent : /^drag|^drop/.test(type) ? DragEvent : type.startsWith('pointer') && window.PointerEvent || MouseEvent
    return e.dispatchEvent(new EventClass(type, {view:window, bubbles:!type.endsWith('enter'), cancelable:true, composed:true,
      pointerType:'mouse', isPrimary:true, clientX:x, clientY:y, ...extra}))
  }
  function at (x, y) {
    let e = document.elementFromPoint(x, y)
    while (e?.shadowRoot?.elementFromPoint(x, y) && e.shadowRoot.elementFromPoint(x, y) !== e) e = e.shadowRoot.elementFromPoint(x, y)
    if (!e) throw Error('坐标不在可见页面内')
    return e
  }
  function mouse () {
    const held = state.mouse ??= {x:innerWidth/2, y:innerHeight/2, buttons:0, down:null}
    const button = {left:0,middle:1,right:2,back:3,forward:4}[q.button || 'left']
    const mask = [1,4,2,8,16][button]
    if (q.x !== undefined) { held.x = q.x; held.y = q.y }
    const {x, y} = held
    const e = at(x, y)
    const fire = (type, extra) => pointer(e, type, x, y, {button, buttons:held.buttons, ...extra})
    const down = () => {
      held.buttons |= mask
      held.down = e
      const go = fire('pointerdown')
      if (!fire('mousedown', {detail:1}) || !go) return
      const field = e.closest('input,select,textarea,button,a[href],[tabindex],[contenteditable]')
      field ? field.focus() : document.activeElement?.blur()
    }
    const up = () => {
      held.buttons &= ~mask
      fire('pointerup'); fire('mouseup', {detail:1})
      if (held.down === e) {
        if (button === 0) fire('click', {detail:1})
        else if (button === 2) fire('contextmenu')
        else fire('auxclick', {detail:1})
      }
      held.down = null
    }
    if (op === 'mouse_wheel') {
      const left = q.dx || 0, top = q.dy || 0
      if (pointer(e, 'wheel', x, y, {deltaX:left, deltaY:top})) {
        let box = e
        const scrolls = n => {
          const style = getComputedStyle(n)
          return top && n.scrollHeight > n.clientHeight && /auto|scroll/.test(style.overflowY) || left && n.scrollWidth > n.clientWidth && /auto|scroll/.test(style.overflowX)
        }
        while (box && !scrolls(box)) box = box.parentElement
        ;(box || window).scrollBy({left, top, behavior:'instant'})
      }
      return {ok:true}
    }
    if (op !== 'mouse_up') for (const type of ['pointerover','mouseover','pointermove','mousemove']) fire(type, {button:0})
    if (op === 'mouse_down' || op === 'mouse_click') down()
    if (op === 'mouse_up' || op === 'mouse_click') up()
    return {ok:true, x, y}
  }
  function drag () {
    const one = s => { const e = lookup(s)[0]; if (!visible(e)) throw Error('没有找到可见的拖放元素'); return e }
    const from = one(q.from), to = one(q.to)
    from.scrollIntoView({block:'nearest',behavior:'instant'})
    const center = e => { const b = e.getBoundingClientRect(); return [b.x+b.width/2, b.y+b.height/2] }
    const start = center(from)
    const source = from.closest('[draggable=true],a[href],img')
    pointer(from, 'pointerdown', ...start, {buttons:1}); pointer(from, 'mousedown', ...start, {buttons:1, detail:1})
    const dataTransfer = new DataTransfer()
    const native = source && source.draggable && pointer(source, 'dragstart', ...start, {dataTransfer, buttons:1})
    to.scrollIntoView({block:'nearest',behavior:'instant'})
    const end = center(to)
    if (native) {
      pointer(to, 'dragenter', ...end, {dataTransfer, buttons:1, bubbles:true})
      // As in a browser, only a target that cancels dragover takes the drop.
      const taken = !pointer(to, 'dragover', ...end, {dataTransfer, buttons:1})
      if (taken) pointer(to, 'drop', ...end, {dataTransfer})
      pointer(source, 'dragend', ...end, {dataTransfer})
      if (!taken) throw Error('目标不接受拖放')
      return {ok:true}
    }
    for (let i = 1; i <= 5; i++) {
      const x = start[0] + (end[0]-start[0])*i/5, y = start[1] + (end[1]-start[1])*i/5
      const over = i === 5 ? to : document.elementFromPoint(x, y) || to
      pointer(over, 'pointermove', x, y, {buttons:1}); pointer(over, 'mousemove', x, y, {buttons:1})
    }
    pointer(to, 'pointerup', ...end); pointer(to, 'mouseup', ...end)
    return {ok:true}
  }
  function insert (e, text) {
    if (e.readOnly || disabled(e)) throw Error('不能在此处输入')
    if (document.execCommand('insertText',false,text)) return
    if (!e.setRangeText) throw Error('请先聚焦输入框')
    e.setRangeText(text,e.selectionStart,e.selectionEnd,'end')
    e.dispatchEvent(new InputEvent('input',{bubbles:true,data:text,inputType:'insertText'}))
  }
  function press (raw, typed) {
    const e = document.activeElement
    const parts = typed || raw === '+' ? [raw] : raw.split('+')
    let key = parts.pop()
    if (typed) key = {'\n':'Enter','\r':'Enter','\t':'Tab'}[key] || key
    key = {Space:' ', Esc:'Escape', Return:'Enter'}[key] || key
    const shiftKey = parts.includes('Shift'), ctrlKey = parts.includes('Control') || parts.includes('Ctrl')
    const metaKey = parts.includes('Meta') || parts.includes('Command'), altKey = parts.includes('Alt')
    const code = /^[a-z]$/i.test(key) ? 'Key'+key.toUpperCase() : /^\d$/.test(key) ? 'Digit'+key : key === ' ' ? 'Space' : key
    // Pages still read keyCode, which the constructor does not take.
    const keyCode = {Enter:13,Tab:9,Escape:27,Backspace:8,Delete:46,' ':32,PageUp:33,PageDown:34,End:35,Home:36,ArrowLeft:37,ArrowUp:38,ArrowRight:39,ArrowDown:40}[key] ||
      (/^[a-z\d]$/i.test(key) ? key.toUpperCase().charCodeAt(0) : 0)
    const fire = type => {
      const event = new KeyboardEvent(type,{key,code,shiftKey,ctrlKey,metaKey,altKey,bubbles:true,composed:true,cancelable:true})
      for (const k of ['keyCode','which']) Object.defineProperty(event,k,{value:type === 'keypress' && key.length === 1 ? key.charCodeAt(0) : keyCode})
      return e.dispatchEvent(event)
    }
    if (fire('keydown')) {
      if ((ctrlKey || metaKey) && key.toLowerCase() === 'a') e.select ? e.select() : getSelection().selectAllChildren(e)
      else if (key === ' ' && e.matches('button,summary,input[type=checkbox],input[type=radio],input[type=button],input[type=submit]')) e.click()
      else if (!ctrlKey && !metaKey && !altKey && [...key].length === 1 && fire('keypress')) insert(e,key)
      else if (key === 'Enter' && fire('keypress')) {
        if (e.matches('textarea,[contenteditable]')) insert(e,'\n')
        else if (e.matches('button,a')) e.click()
        else e.form?.requestSubmit()
      } else if (key === 'Tab') {
        const tabs = [...document.querySelectorAll('input,select,textarea,button,a[href],[tabindex],[contenteditable]')].filter(n => visible(n) && !disabled(n) && n.tabIndex >= 0)
        tabs[(tabs.indexOf(e)+(shiftKey?-1:1)+tabs.length)%tabs.length]?.focus()
      } else if (key === 'Backspace' || key === 'Delete') document.execCommand(key === 'Backspace' ? 'delete' : 'forwardDelete')
      else if (key === 'ArrowDown' || key === 'ArrowUp') {
        const d = key === 'ArrowUp' ? -1 : 1
        if (e.options) { e.selectedIndex=Math.max(0,Math.min(e.options.length-1,e.selectedIndex+d)); inputEvents(e) }
        else window.scrollBy(0,d*40)
      } else if (['PageUp','PageDown','Home','End'].includes(key) && !e.matches('input,textarea,select,[contenteditable]')) {
        const page = innerHeight * 0.9
        window.scrollTo({top:{PageUp:scrollY-page,PageDown:scrollY+page,Home:0,End:document.documentElement.scrollHeight}[key],behavior:'instant'})
      } else if ((key === 'Home' || key === 'End') && e.setSelectionRange) {
        const i = key === 'Home' ? 0 : e.value.length; e.setSelectionRange(i,i)
      } else if ((key === 'ArrowLeft'||key === 'ArrowRight') && e.setSelectionRange) {
        const i=Math.max(0,e.selectionStart+(key === 'ArrowLeft'?-1:1)); e.setSelectionRange(i,i)
      }
    }
    fire('keyup')
  }
  if (op === 'keypress') press(q.key)
  if (op === 'type') for (const ch of q.input) press(ch,true)
  if (op === 'inserttext') insert(document.activeElement,q.text)
  return {ok:true}
}
