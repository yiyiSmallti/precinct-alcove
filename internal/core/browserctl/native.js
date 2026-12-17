// Around one piece of real input: 'arm' before it is sent, 'settle' after.
// The page hears the input as the user's, so what would open a window of the
// system's is kept from doing so: file pickers, context menus, dragging out.
async (op, want, count, ms) => {
  const key = Symbol.for('alcove.browser.hand')
  if (op === 'arm') {
    window[key]?.stop()
    const undo = [], hand = window[key] = {seen:0, last:null, file:false, heard:{}, active:document.activeElement,
      stop () { clearTimeout(hand.timer); for (const fn of undo.splice(0)) fn(); if (window[key] === hand) delete window[key] }}
    const on = (type, fn, capture = true) => {
      addEventListener(type, fn, capture)
      undo.push(() => removeEventListener(type, fn, capture))
    }
    hand.timer = setTimeout(hand.stop, ms) // nobody may come back: the page could be waiting on a dialog
    hand.done = new Promise(resolve => {
      on(want, e => { if (e.isTrusted && ++hand.seen >= count) resolve(true) })
    })
    on('keydown', e => { if (e.isTrusted) hand.last = e })
    for (const type of ['focus', 'focusin', 'blur', 'focusout']) on(type, e => { if (e.target !== window) hand.heard[type] = true })
    on('click', e => {
      const t = e.composedPath()[0]
      if (t?.matches?.('input[type=file]')) { e.preventDefault(); hand.file = true }
    })
    on('dragstart', e => { if (e.isTrusted) e.preventDefault() })
    // Refused last, so that the page's own menu does not take it for done.
    on('contextmenu', e => {
      if (!e.isTrusted) return
      for (const name of ['stopPropagation', 'stopImmediatePropagation']) {
        const original = e[name]
        e[name] = function () { e.preventDefault(); return original.call(e) }
      }
    })
    on('contextmenu', e => { if (e.isTrusted) e.preventDefault() }, false)
    return true
  }
  const hand = window[key]
  if (!hand) return {seen:true, gone:true} // another document by now
  const seen = await Promise.race([hand.done, new Promise(done => setTimeout(done, ms, false))])
  await new Promise(done => setTimeout(done, 20)) // the click after its mouseup
  const e = document.activeElement
  if (!document.hasFocus() && e && e !== hand.active) {
    // The window's keyboard stays the user's, and WebKit then moves the focus
    // without telling the page all of it.
    const tell = (to, type, other, bubbles) => {
      if (to && to !== document.body && !hand.heard[type]) to.dispatchEvent(new FocusEvent(type, {bubbles, composed:true, relatedTarget:other}))
    }
    tell(hand.active, 'blur', e, false)
    tell(hand.active, 'focusout', e, true)
    tell(e, 'focus', hand.active, false)
    tell(e, 'focusin', hand.active, true)
  }
  hand.stop()
  return {seen, file:hand.file, prevented:!!hand.last?.defaultPrevented}
}
