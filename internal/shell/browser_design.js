(() => {
  window.__alcoveDesign?.('stop')
  const host = document.createElement('div')
  host.style.cssText = 'all:initial!important;position:fixed!important;inset:0!important;z-index:2147483647!important;cursor:crosshair!important;touch-action:none!important'
  const canvas = document.createElement('canvas')
  canvas.style.cssText = 'display:block;width:100%;height:100%'
  host.attachShadow({mode:'closed'}).append(canvas)
  document.documentElement.append(host)
  const ctx = canvas.getContext('2d')
  let selected = [], strokes = [], line, hover, draw = false, locked = false, snapshot
  const controller = new AbortController()
  function target(x,y) {
    let el = document.elementsFromPoint(x,y).find(e => e !== host)
    while (el?.shadowRoot) {
      const child = el.shadowRoot.elementFromPoint(x,y)
      if (!child || child === el) break
      el = child
    }
    return el
  }
  function selector(el) {
    const path = []
    for (let n=el; n && path.length < 15; n=n.parentElement) {
      if (n.id && n.getRootNode().querySelectorAll('#'+CSS.escape(n.id)).length === 1) {
        path.unshift('#'+CSS.escape(n.id))
        break
      }
      let part = CSS.escape(n.localName)
      if (n.parentElement && n.parentElement.children.length > 1) {
        part += ':nth-child('+(Array.prototype.indexOf.call(n.parentElement.children,n)+1)+')'
      }
      path.unshift(part)
    }
    return path.join(' > ').slice(0,700)
  }
  function react(el) {
    const chain = []
    try {
      const key = Object.keys(el).find(k => /^__react(Fiber|InternalInstance)\$/.test(k))
      let node = key && el[key]
      for (let i=0; node && i<40 && chain.length<6; i++,node=node.return) {
        const t = node.type || node.elementType
        if (!t || typeof t === 'string') continue
        const name = t.displayName || t.name || t.render?.name || t.type?.name
        if (name && !chain.includes(name)) chain.unshift(name)
      }
    } catch {}
    return chain.join(' > ').slice(0,500)
  }
  // Build a bounded structural snippet without cloning live form state,
  // inline handlers, arbitrary data attributes or executable subtrees.
  function snippet(root) {
    let count = 0
    function visit(n,depth) {
      if (++count > 80 || depth>8) return ''
      if (n.nodeType===3) return n.data.slice(0,200).replaceAll('&','&amp;').replaceAll('<','&lt;')
      if (n.nodeType!==1 || n===host || n.matches('style,script,noscript,template,iframe,object,embed,[hidden]')) return ''
      const tag=n.localName
      let out='<'+tag
      for (const a of n.attributes) {
        if (!/^(id|class|name|type|role|alt|title|placeholder|for|aria-label)$/.test(a.name)) continue
        out+=' '+a.name+'="'+a.value.slice(0,200).replaceAll('&','&amp;').replaceAll('"','&quot;')+'"'
      }
      out+='>'
      if (!n.matches('textarea,select,input') && !n.isContentEditable) {
        for (const child of n.childNodes) {
          if (count>=80 || out.length>=4096) break
          out+=visit(child,depth+1)
        }
      }
      return out+'</'+tag+'>'
    }
    return visit(root,0).slice(0,4096)
  }
  function inspect(el) {
    if (!el.isConnected) throw Error('元素已离开页面')
    const style = getComputedStyle(el)
    const keys = ['display','position','width','height','margin','padding','color','background-color',
      'border','border-radius','font-family','font-size','font-weight','line-height','text-align','z-index']
    const rect=el.getBoundingClientRect()
    return {selector:selector(el),html:snippet(el),react:react(el),
      box:[rect.x,rect.y,rect.width,rect.height].map(Math.round),
      styles:keys.map(k => k+': '+style.getPropertyValue(k).slice(0,160)).join('; ')}
  }
  function paint() {
    const ratio=Math.min(devicePixelRatio,2)
    const width=Math.round(innerWidth*ratio),height=Math.round(innerHeight*ratio)
    if (canvas.width!==width || canvas.height!==height) {canvas.width=width;canvas.height=height}
    ctx.setTransform(ratio,0,0,ratio,0,0)
    ctx.clearRect(0,0,innerWidth,innerHeight)
    ctx.lineJoin=ctx.lineCap='round'
    ctx.font='bold 12px system-ui'
    function outline(el,caption,color) {
      const r=el.getBoundingClientRect()
      ctx.lineWidth=2
      ctx.strokeStyle=ctx.fillStyle=color
      ctx.strokeRect(r.x,r.y,r.width,r.height)
      const w=Math.min(innerWidth,ctx.measureText(caption).width+12)
      const x=Math.max(0,Math.min(r.x,innerWidth-w)),y=r.top>=20?r.top-20:r.top
      ctx.fillRect(x,y,w,20)
      ctx.fillStyle='white'
      ctx.fillText(caption,x+6,y+14,w-10)
    }
    if (locked && !strokes.length && selected.length===1) return
    selected.forEach((el,i)=>outline(el,String(i+1),'#2154bd'))
    if (hover && !draw && !locked && !selected.includes(hover)) {
      outline(hover,(react(hover)||hover.localName)+' · '+selector(hover).slice(-45),'#5741b6')
    }
    ctx.lineWidth=3
    ctx.strokeStyle='#e53436'
    for (const points of strokes) {
      ctx.beginPath()
      for (const [x,y] of points) ctx.lineTo(x-scrollX,y-scrollY)
      ctx.stroke()
    }
  }
  function listen(name,fn) {window.addEventListener(name,fn,{capture:true,signal:controller.signal})}
  function eat(e){e.preventDefault();e.stopImmediatePropagation()}
  listen('pointerdown',e=>{
    eat(e)
    if (locked || e.button!==0) return
    if (draw) {
      if (strokes.length>=100) return
      line=[[e.pageX,e.pageY]]
      strokes.push(line)
      host.setPointerCapture(e.pointerId)
    } else {
      const el=target(e.clientX,e.clientY)
      if (!el) return
      if (!(e.shiftKey || e.ctrlKey || e.metaKey)) selected=[el]
      else if (selected.includes(el)) selected=selected.filter(n=>n!==el)
      else if (selected.length<32) selected.push(el)
    }
    paint()
  })
  listen('pointermove',e=>{
    if (locked) return
    if (line && line.length<3000) line.push([e.pageX,e.pageY])
    else if (!draw) hover=target(e.clientX,e.clientY)
    paint()
  })
  for (const event of ['pointerup','pointercancel']) listen(event,e=>{eat(e);line=null})
  for (const event of ['click','dblclick','contextmenu']) listen(event,eat)
  listen('resize',paint)
  listen('scroll',paint)
  listen('pagehide',()=>window.__alcoveDesign?.('stop'))
  function geometry() {
    return JSON.stringify([innerWidth,innerHeight,scrollX,scrollY,...selected.map(el => {
      if (!el.isConnected) return null
      const r=el.getBoundingClientRect()
      return [r.x,r.y,r.width,r.height].map(Math.round)
    })])
  }
  window.__alcoveDesign = async cmd => {
    if (cmd==='verify') return JSON.stringify(locked && snapshot===geometry())
    if (cmd==='stop') {
      controller.abort()
      host.remove()
      delete window.__alcoveDesign
      return '{}'
    }
    if (cmd==='clear') {selected=[];strokes=[];line=null}
    if (cmd==='undo') {
      if (draw) strokes.pop()
      else selected.pop()
    }
    if (cmd==='draw' || cmd==='pick') {draw=cmd==='draw';line=null}
    locked=cmd==='capture'
    hover=null
    paint()
    if (locked) {
      await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))
      snapshot=geometry()
      return JSON.stringify({width:innerWidth,height:innerHeight,items:selected.map(inspect),strokes:strokes.length})
    }
    return '{}'
  }
  paint()
  return '{}'
})()
