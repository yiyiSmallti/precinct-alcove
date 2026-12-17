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
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	js := `
 const run = (` + pageScript + `)
 const log = (` + logScript + `)
 const assert = (v,reason) => { if (!v) throw Error(reason) }
 document.body.innerHTML = '<h1>Sample</h1><input aria-label="Name"><button>Go</button><select><option value="a">A</option><option value="b">B</option></select><input type="file">'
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
