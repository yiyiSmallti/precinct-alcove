//go:build e2e

package browserctl

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// An isolated, non-persistent WKWebView. No installed browser, network,
// model, account, or running Alcove instance is used by this test.
func TestBrowserWebKit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute) // mostly compiling, on a busy machine
	defer cancel()
	js := `
 const run = (` + pageScript + `)
 const log = (` + logScript + `)
 const assert = (v,reason) => { if (!v) throw Error(reason) }
 document.body.innerHTML = '<h1>Sample</h1><input aria-label="Name"><button>Go</button><select><option value="a">A</option><option value="b">B</option></select><input type="file">'
 let trusted=0 // what tells the user's hand from the Agent's (shell's browser_records.js)
 for (const type of ['pointerdown','keydown']) addEventListener(type,e=>{if(e.isTrusted)trusted++},true)
 const input = document.querySelector('input'), btn = document.querySelector('button')
 const snap = await run('snapshot',{})
 assert(snap.tree.includes('Sample'), snap.tree)
 const ref = '@'+snap.tree.match(/textbox "Name" \[ref=(e\d+)\]/)[1]
 assert((await run('snapshot',{delta:true})).kind === 'unchanged','delta')
 await run('fill',{element:ref,value:'hello'})
 assert((await run('get',{selector:'input',what:'value'})).value === 'hello','fill')
 await run('select',{selector:'select',value:'b'})
 assert(document.querySelector('select').value === 'b','select')
 let clicks=0,hover=0,doubles=0,keys=0
 btn.onclick=()=>clicks++
 btn.ondblclick=()=>doubles++
 btn.onmouseenter=()=>hover++
 input.onkeydown=()=>keys++
 await run('hover',{selector:'button'})
 await run('click',{selector:'//button'})
 await run('dblclick',{selector:'button'})
 assert(clicks === 3 && doubles === 1 && hover > 0,'mouse')
 input.focus()
 await run('keypress',{key:'Escape'})
 assert(keys===1,'key')
 await run('upload',{selector:'input[type=file]'},[{name:'a.txt',data:'aGk=',type:'text/plain'}],location.href)
 assert(document.querySelector('input[type=file]').files[0].size===2,'upload')
 assert((await run('snapshot',{})).tree.includes('[value="hello"]'),'value shown')
 input.type='password'
 assert(!(await run('snapshot',{})).tree.includes('hello'),'password hidden')
 const attempt = async (op,q) => { try { return JSON.stringify(await run(op,q)) } catch (e) { return '' } }
 const pw = document.createElement('p')
 pw.innerHTML = '<input id="pw" type="password" value="s3cret"><b>kept</b>'
 document.body.append(pw)
 const reads = async when => {
   for (const q of [{what:'value',selector:'#pw'},{what:'attr',name:'VALUE',selector:'#pw'},{what:'count',selector:'#pw[value^=s]'},{what:'count',selector:'//p[input[starts-with(@value,"s")]]'}]) {
     assert(await attempt('get',q)==='',when+' '+JSON.stringify(q))
   }
   const html = (await run('get',{what:'html'})).html
   assert(html.includes('id="pw"') && html.includes('<b>kept</b>') && !html.includes('s3cret'),when+' html '+html)
   assert(!JSON.stringify(await run('snapshot',{full:true})).includes('s3cret'),when+' snapshot')
   pw.firstChild.setAttribute('role','button')
   assert(!JSON.stringify(await run('snapshot',{full:true})).includes('s3cret'),when+' name')
   pw.firstChild.removeAttribute('role')
 }
 await reads('password')
 pw.firstChild.type='text'
 await reads('shown')
 log('reset')
 await reads('handed back')
 assert(pw.firstChild.getAttribute('value')==='s3cret','page changed')
 pw.remove()
 input.type='text'
 await run('select',{selector:'select',value:'A'})
 assert(document.querySelector('select').value === 'a','select label')
 await run('find',{locator:'label',value:'name',action:'fill',text:'found'})
 assert(input.value==='found','find fill')
 clicks=0
 await run('find',{locator:'role',value:'button',name:'Go',action:'click'})
 await run('find',{locator:'text',value:'Go',action:'click'})
 assert(clicks===2,'find click '+clicks)
 const spot = btn.getBoundingClientRect(), x = spot.x+3, y = spot.y+3
 await run('mouse_click',{x,y})
 await run('mouse_down',{x,y}); await run('mouse_up',{})
 assert(clicks===4,'mouse click '+clicks)
 let menu=0; btn.oncontextmenu=e=>{menu++;e.preventDefault()}
 await run('mouse_click',{x,y,button:'right'})
 assert(clicks===4 && menu===1,'right click')
 let wheel=0; btn.onwheel=e=>{wheel=e.deltaY}
 await run('mouse_wheel',{dy:30})
 assert(wheel===30,'wheel')
 await run('focus',{selector:'input'}); await run('clear',{selector:'input'})
 let codes=[]; input.addEventListener('keydown',e=>codes.push(e.keyCode))
 await run('type',{input:'a1'})
 assert(input.value==='a1' && codes.join()==='65,49','type '+input.value+codes)
 const box = document.createElement('div')
 box.innerHTML='<p draggable="true" id="from">from</p><p id="to">to</p>'
 document.body.append(box)
 let dropped=''
 const from = box.querySelector('#from'), to = box.querySelector('#to')
 from.ondragstart=e=>e.dataTransfer.setData('text/plain','card')
 let refused=false
 try { await run('drag',{from:'#from',to:'#to'}) } catch { refused=true }
 assert(refused,'drop not taken')
 to.ondragover=e=>e.preventDefault()
 to.ondrop=e=>{dropped=e.dataTransfer.getData('text/plain')}
 await run('drag',{from:'#from',to:'#to'})
 assert(dropped==='card','drag '+dropped)
 await run('highlight',{selector:'#to'})
 assert(to.getAttribute('style')===null && to.getAnimations().length===1,'highlight')
 let moved=false
 try { await run('click',{selector:'button'},null,'https://other.test') } catch { moved=true }
 assert(moved && clicks===4,'expected url')
 assert((await run('get',{what:'title'},null,'https://example.test')).title==='','url without slash')
 input.remove()
 let stale=false
 try { await run('click',{element:ref}) } catch { stale=true }
 assert(stale,'ref stale')
 assert(await run('wait',{selector:'h1',text:'Sample'}),'wait')
 log('capture_start')
 console.warn('first');console.log('last')
 await fetch('data:text/plain,ok')
 assert(log('console',1).entries[0].text==='last' && log('console',1).truncated,'log limit')
 assert(log('network',10).entries.some(e=>e.status===200),'network')
 log('capture_stop');console.warn('stop')
 assert(log('console',1).entries[0].text==='last','stop')
 assert(trusted===0,'the Agent passed for the user')
 return 'passed'
 `
	cmd := exec.CommandContext(ctx, "swift", "-module-cache-path", t.TempDir(), "-")
	cmd.Stdin = strings.NewReader(`import WebKit
import AppKit
let app = NSApplication.shared
let config = WKWebViewConfiguration()
config.websiteDataStore = .nonPersistent()
let web = WKWebView(frame:NSRect(x:0,y:0,width:500,height:500),configuration:config)
class Delegate: NSObject, WKNavigationDelegate {
 func webView(_ view: WKWebView, didFinish navigation: WKNavigation!) {
   view.callAsyncJavaScript(#"""
` + js + `
"""#,arguments:[:],in:nil,in:.page) { result in
     switch result {
       case .success(let value): print(value as Any);exit(0)
       case .failure(let error): print(error as NSError);exit(1)
     }
   }
 }
}
let delegate = Delegate()
web.navigationDelegate = delegate
web.loadHTMLString("<html><body></body></html>",baseURL:URL(string:"https://example.test/"))
RunLoop.main.run()
`)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "passed") {
		t.Fatalf("WebKit: %v %s", err, out)
	}
}
