// Evaluated as an expression in one WebView. References belong to the
// document, never to a selector that could silently match a replacement.
async (op, q, files, expectedURL) => {
  if (expectedURL && location.href !== expectedURL) throw Error('页面已变化，请重新确认')
  const state = window[Symbol.for('alcove.browser.refs')] ??= {
    ids: new WeakMap(), refs: new Map(), next: Math.floor(Math.random() * 1e9)
  }
  const target = q.element || q.selector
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
  const normalize = str => (str || '').replace(/\s+/g, ' ').trim().slice(0, 500)
  if (op === 'snapshot' || op === 'annotate') {
    const annotations = []
    const roles = {A:'link', BUTTON:'button', TEXTAREA:'textbox', SELECT:'combobox', OPTION:'option',
      IMG:'img', NAV:'navigation', MAIN:'main', HEADER:'banner', FOOTER:'contentinfo', FORM:'form',
      UL:'list', OL:'list', LI:'listitem', TABLE:'table', TR:'row', TH:'columnheader', TD:'cell',
      SUMMARY:'button', DIALOG:'dialog', ARTICLE:'article', ASIDE:'complementary', PROGRESS:'progressbar'}
    const inputRoles = {checkbox:'checkbox',radio:'radio',button:'button',submit:'button',reset:'button',
      range:'slider',number:'spinbutton',search:'searchbox',file:'button'}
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
      let role = e.getAttribute('role') || (heading ? 'heading' : tag === 'INPUT' ? inputRoles[e.type] || 'textbox' : roles[tag])
      const active = interactive.has(role) || e.tabIndex >= 0 || !!e.onclick || e.hasAttribute('contenteditable') || style.cursor === 'pointer' && e.parentElement && getComputedStyle(e.parentElement).cursor !== 'pointer'
      if (!role && active) role = e.isContentEditable ? 'textbox' : 'button'
      const leaf = active || heading
      const named = e.getAttribute('aria-labelledby')?.split(/\s+/).map(id => document.getElementById(id)?.textContent).join(' ')
      const label = normalize(named || e.getAttribute('aria-label') || e.labels?.[0]?.innerText || e.alt ||
        (tag === 'INPUT' && role === 'button' && e.type !== 'file' ? e.value : '') ||
        (leaf && tag !== 'SELECT' ? e.innerText : '') || e.placeholder || e.title)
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
    switch (q.what) {
      case 'text': { const text = e.innerText ?? e.textContent; return {text:text.slice(0, 500000), truncated:text.length > 500000} }
      case 'html': { const html = e.innerHTML; return {html:html.slice(0, 500000), truncated:html.length > 500000} }
      case 'attr': return {attr:e.getAttribute(q.name)}
      case 'value': return {value:e.value ?? e.textContent}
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
  if (el) {
    if (disabled(el) && !['scrollintoview','hover'].includes(op)) throw Error('元素已禁用')
    if (op !== 'upload' && !visible(el)) throw Error('元素不可见')
    el.scrollIntoView({block:'nearest',inline:'nearest',behavior:'instant'})
  }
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
    const option = [...(el.options || [])].find(o => o.value === q.value)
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
    const key = parts.pop()
    const shiftKey = parts.includes('Shift'), ctrlKey = parts.includes('Control') || parts.includes('Ctrl')
    const metaKey = parts.includes('Meta') || parts.includes('Command'), altKey = parts.includes('Alt')
    const fire = type => e.dispatchEvent(new KeyboardEvent(type,{key,code:/^[a-z]$/i.test(key)?'Key'+key.toUpperCase():key,
      shiftKey,ctrlKey,metaKey,altKey,bubbles:true,composed:true,cancelable:true}))
    if (fire('keydown')) {
      if ((ctrlKey || metaKey) && key.toLowerCase() === 'a') e.select ? e.select() : getSelection().selectAllChildren(e)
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
