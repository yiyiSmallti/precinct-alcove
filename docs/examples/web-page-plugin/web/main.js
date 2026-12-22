'use strict'
const FOCUS = 25 * 60
let left = FOCUS
let timer = 0
const $ = (id) => document.getElementById(id)

const draw = () => {
  $('clock').value = String(Math.floor(left / 60)).padStart(2, '0') + ':' + String(left % 60).padStart(2, '0')
  $('phase').textContent = left ? '专注' : '休息一下'
  $('toggle').textContent = timer ? '暂停' : '开始'
}
const stop = () => { clearInterval(timer); timer = 0 }

$('toggle').onclick = () => {
  if (timer) stop()
  else if (left) timer = setInterval(() => { left--; if (!left) stop(); draw() }, 1000)
  draw()
}
$('reset').onclick = () => { stop(); left = FOCUS; draw() }
draw()

// 带边车的插件还可以这样和边车来往：
//   alcove.page.onDidChange((data) => { … })     边车给的数据，变了就再调一次
//   await alcove.page.action('save', { … })      边车收到 onUiAction
