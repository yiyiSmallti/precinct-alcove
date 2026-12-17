// Run the shipped picker against a small deterministic DOM and canvas.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const events = {}
let mounted = false
const noop = () => {}
const ctx = new Proxy({measureText: () => ({width: 10})}, {
  get: (obj, key) => obj[key] ?? noop
})
const host = {style:{}, attachShadow:()=>({append:noop}), setPointerCapture:noop,
  remove(){mounted=false}}
const canvas = {style:{},getContext:()=>ctx}
globalThis.window=globalThis
Object.assign(globalThis,{
  innerWidth:640,innerHeight:480,scrollX:0,scrollY:0,devicePixelRatio:1,
  CSS:{escape:s=>s}, location:{href:'https://example.org/orders'},
  requestAnimationFrame:cb=>cb(), addEventListener:(name,fn)=>{events[name]=fn},
  document:{documentElement:{append(){mounted=true}},
    createElement:name=>name==='div'?host:canvas,
    elementsFromPoint:()=>[host,frame],defaultView:window}
})
function element(ownerDocument,localName,id,rect){
  return {ownerDocument,localName,id,nodeType:1,isConnected:true,attributes:[],childNodes:[],
    getBoundingClientRect:()=>rect,getRootNode:()=>({querySelectorAll:()=>[1]}),matches:()=>false}
}
const frame=Object.assign(element(document,'iframe','orders',{x:10,y:20,width:408,height:208}),
  {clientLeft:2,clientTop:2,offsetWidth:204,offsetHeight:104,clientWidth:200,clientHeight:100})
const child=frame.contentDocument={
  defaultView:{frameElement:frame,getComputedStyle:()=>({getPropertyValue:()=> 'red'})},
  elementFromPoint(x,y){assert.equal(x,15);assert.equal(y,25);return button}
}
const button=element(child,'button','ok',{x:10,y:20,width:75,height:25})
button.__reactFiber$test={type:{name:'OrderButton'}}
button.childNodes.push({nodeType:3,data:'Submit'})
const pointer={button:0,pageX:44,pageY:74,clientX:44,clientY:74,preventDefault:noop,stopImmediatePropagation:noop}
async function run(){
  eval(fs.readFileSync(0,'utf8'))
  const action=window.__alcoveDesign
  events.pointerdown(pointer)
  const pick=JSON.parse(await action('capture')).items[0]
  assert.equal(pick.selector,'#orders → #ok')
  assert.equal(pick.html,'<button>Submit</button>')
  assert.equal(pick.react,'OrderButton')
  assert.deepEqual(pick.box,[34,64,150,50])
  assert.match(pick.styles,/color: red/)
  assert.equal(await action('verify'),'true')
  location.href+='#/settings'
  assert.equal(await action('verify'),'false')
  await action('draw')
  events.pointerdown(pointer)
  events.pointermove({...pointer,pageX:110,pageY:120})
  events.pointerup(pointer)
  await action('pause')
  assert.equal(mounted,false)
  events.pointerdown({...pointer,preventDefault:()=>assert.fail('intercepted paused page')})
  scrollY=500
  await action('resume')
  assert.equal(mounted,true)
  const hidden=JSON.parse(await action('capture'))
  assert.equal(hidden.strokes,1)
  assert.equal(hidden.offscreen,true)
  assert.deepEqual(hidden.items,[pick])
  scrollY=0
  await action('resume')
  const visible=JSON.parse(await action('capture'))
  assert.equal(visible.offscreen,false)
  assert.equal(visible.strokes,1)
  await action('clear')
  const empty=JSON.parse(await action('capture'))
  assert.equal(empty.strokes+empty.items.length,0)
  await action('stop')
  assert.equal(mounted,false)
}
run().catch(e=>{console.error(e);process.exitCode=1})
