//go:build e2e

package webnative

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
)

// A window of MyGo's own, hidden, with one page of a local server in a
// session that keeps nothing. No Alcove runs and no account or network is
// used.

func init() { runtime.LockOSThread() }

var (
	view *mygo.WebView
	win  *mygo.Window
	site *httptest.Server
	text string
)

func TestMain(m *testing.M) {
	site = httptest.NewServer(sitePages())
	mygo.App.SetName("alcove-webnative-test")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyProhibited)
	code := 1
	mygo.App.WhenReady(func() {
		win = mygo.NewWindow(mygo.WindowOptions{X: -5000, Y: 100, Width: 600, Height: 500, Content: ui.View(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ui.TextInput(c, &text).AutoFocus()
				if view != nil {
					ui.WebView(c, view).Grow(1)
				}
			})
		})})
		var err error
		view, err = win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession()}})
		if err != nil {
			panic(err)
		}
		view.Page().OnWillNavigate(func(*mygo.NavigateEvent) {})
		view.Page().OnDidFailLoad(func(e *mygo.LoadError) { fmt.Println("load failed:", e.URL, e.Description) })
		win.Invalidate()
		go func() {
			code = m.Run()
			os.Exit(code)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Println(err)
	}
	os.Exit(code)
}

func sitePages() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><meta charset=utf-8><body style="margin:0;height:3000px">
<button id=b style="position:absolute;left:20px;top:20px;width:100px;height:40px">Go</button>
<input id=i style="position:absolute;left:20px;top:80px;width:200px">
<script>
window.log=[]
for (const t of ['mousemove','mousedown','mouseup','click','dblclick','keydown','keypress','keyup','beforeinput','input','wheel','contextmenu','auxclick','focus','blur'])
 addEventListener(t,e=>log.push(t+':'+(e.key||e.data||e.button||e.deltaY||'')+':'+e.isTrusted+':'+(e.target.id||'')+':'+(e.keyCode||'')+':'+(e.code||'')),true)
</script>`)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename=big.bin")
		w.Header().Set("ETag", "\"one\"")
		http.ServeContent(slow{w}, r, "big.bin", time.Unix(1e9, 0), bytes.NewReader(big))
	})
	mux.HandleFunc("/norange", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename=n.bin")
		for i := 0; i < 20; i++ {
			w.Write(big[:100<<10])
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	})
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Reply", "yes")
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc", HttpOnly: true})
		fmt.Fprintf(w, `{"method":%q,"big":%q}`, r.Method, strings.Repeat("x", 300<<10))
	})
	mux.HandleFunc("/s.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Cache-Control", "max-age=600")
		fmt.Fprint(w, "window.loaded=1")
	})
	return mux
}

var big = bytes.Repeat([]byte("0123456789abcdef"), 256<<10) // 4 MiB

// slow writes a response over two seconds or so.
type slow struct{ http.ResponseWriter }

func (s slow) Write(p []byte) (int, error) {
	time.Sleep(15 * time.Millisecond)
	n, err := s.ResponseWriter.Write(p)
	s.ResponseWriter.(http.Flusher).Flush()
	return n, err
}

func eval(t *testing.T, code string) any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	v, err := view.Page().EvalContext(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func open(t *testing.T) {
	t.Helper()
	if err := view.Page().LoadURL(site.URL); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		time.Sleep(50 * time.Millisecond)
		if !view.Page().IsLoading() && eval(t, "return document.readyState==='complete' && !!window.log && innerWidth>0") == true {
			return
		}
	}
	t.Fatal("the page did not load: ", view.Page().URL(), eval(t, "return [document.readyState,!!window.log,innerWidth,document.visibilityState].join()"))
}

func TestInputIsTrusted(t *testing.T) {
	open(t)
	click := func(x, y float64, button string) {
		t.Helper()
		if err := SendMouse(t.Context(), view, Mouse{Type: MouseDown, X: x, Y: y, Button: button, Clicks: 1}, Mouse{Type: MouseUp, X: x, Y: y, Button: button, Clicks: 1}); err != nil {
			t.Fatal(err)
		}
	}
	click(60, 30, "")
	click(60, 90, "")
	time.Sleep(100 * time.Millisecond)
	for _, k := range []string{"a", "B", "Enter", "ArrowLeft", "1", "!", "F2", "Escape"} {
		if err := SendKey(t.Context(), view, Key{Name: k}); err != nil {
			t.Fatal(k, err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err := InsertText(t.Context(), view, "中文"); err != nil {
		t.Fatal(err)
	}
	if err := SendMouse(t.Context(), view, Mouse{Type: MouseWheel, X: 60, Y: 200, DY: 90}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	log := eval(t, "return log.join(' ')").(string)
	for _, want := range []string{"click::true:b", "keydown:a:true:i:65:KeyA", "keydown:B:true:i:66:KeyB", "keydown:Enter:true:i:13:Enter",
		"keydown:ArrowLeft:true:i:37:ArrowLeft", "keydown:!:true:i:49:Digit1", "keydown:Escape:true:i:27:Escape", "input:中文:true:i", "wheel:90:true"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in\n%s", want, log)
		}
	}
	if v := eval(t, "return i.value"); v != "a1!中文B" && v != "a1中文!B" {
		t.Errorf("field: %q", v)
	}
	if text != "" {
		t.Errorf("the window's own field got %q", text)
	}
}

func act(t *testing.T, c browserctl.Command) map[string]any {
	t.Helper()
	v, err := Act(t.Context(), view, c, "")
	if err != nil {
		t.Fatalf("%s: %v", c.Op, err)
	}
	return v.(map[string]any)
}

func TestAct(t *testing.T) {
	open(t)
	eval(t, `document.body.insertAdjacentHTML('beforeend', `+"`"+`
<select id=s style="position:absolute;left:150px;top:20px"><option>a<option>b</select>
<input type=checkbox id=c style="position:absolute;left:250px;top:20px">
<input type=file id=f style="position:absolute;left:20px;top:120px">
<button id=opens style="position:absolute;left:20px;top:160px" onclick="f.click()">pick</button>
<button id=under style="position:absolute;left:20px;top:200px;width:80px;height:30px" onclick="this.hit=1">under</button><div style="position:absolute;left:20px;top:200px;width:80px;height:30px"></div>
<textarea id=a style="position:absolute;left:20px;top:240px;width:200px;height:80px"></textarea>
<button id=far style="position:absolute;left:20px;top:2000px">far</button>`+"`"+`)`)
	if r := act(t, browserctl.Command{Op: "click", Selector: "#b"}); r["input"] != "native" || r["inputNote"] != nil {
		t.Error("click:", r)
	}
	if r := act(t, browserctl.Command{Op: "dblclick", Selector: "#b"}); r["input"] != "native" || r["inputNote"] != nil {
		t.Error("dblclick:", r)
	}
	if log := eval(t, "return log.join(' ')").(string); strings.Contains(log, "click::false") || strings.Count(log, " click::true:b") != 3 || strings.Count(log, "dblclick::true:b") != 1 {
		t.Error("clicks:", log)
	}
	act(t, browserctl.Command{Op: "click", Selector: "#a"})
	if r := act(t, browserctl.Command{Op: "type", Input: "Hi, 你好\nthere"}); r["input"] != "native" || r["inputNote"] != nil {
		t.Error("type:", r)
	}
	if v := eval(t, "return a.value"); v != "Hi, 你好\nthere" {
		t.Errorf("typed %q", v)
	}
	if log := eval(t, "return log.join(' ')").(string); strings.Count(log, "focus::true:a")+strings.Count(log, "focus::false:a") != 1 {
		t.Error("the page did not hear of the focus once:", log)
	}
	if r := act(t, browserctl.Command{Op: "keypress", Key: "Control+a"}); r["input"] != "native" {
		t.Error("select all:", r)
	}
	act(t, browserctl.Command{Op: "inserttext", Text: "新"})
	if v := eval(t, "return a.value"); v != "新" {
		t.Errorf("after select all %q", v)
	}
	if r := act(t, browserctl.Command{Op: "check", Selector: "#c"}); r["input"] != "native" || eval(t, "return c.checked") != true {
		t.Error("check:", r)
	}
	act(t, browserctl.Command{Op: "check", Selector: "#c"})
	if eval(t, "return c.checked") != true {
		t.Error("a second check cleared the box")
	}
	if r := act(t, browserctl.Command{Op: "find", Locator: "text", Value: "far", Action: "click"}); r["input"] != "native" || eval(t, "return scrollY>0") != true {
		t.Error("find:", r)
	}
	if log := eval(t, "return log.join(' ')").(string); !strings.Contains(log, "click::true:far") {
		t.Error("far was not clicked:", log)
	}
	for sel, op := range map[string]string{"#s": "click", "#under": "click", "#b": "hover"} {
		if r := act(t, browserctl.Command{Op: op, Selector: sel}); sel != "#b" && (r["input"] != "page" || r["inputNote"] == "") {
			t.Errorf("%s %s: %v", op, sel, r)
		}
	}
	if eval(t, "return under.hit") != 1.0 {
		t.Error("the covered button was not clicked")
	}
	if r := act(t, browserctl.Command{Op: "click", Selector: "#opens"}); r["input"] != "native" || r["inputNote"] == nil {
		t.Error("a file picker was let through:", r)
	}
	x, y := 60.0, 100.0
	if r := act(t, browserctl.Command{Op: "mouse_click", X: &x, Y: &y, Button: "right"}); r["input"] != "native" {
		t.Error("right click:", r)
	}
	view.Page().SetZoomFactor(1.5)
	defer view.Page().SetZoomFactor(1)
	eval(t, "log.length=0")
	act(t, browserctl.Command{Op: "click", Selector: "#b"})
	if log := eval(t, "return log.join(' ')").(string); !strings.Contains(log, "click::true:b") {
		t.Error("zoomed:", log)
	}
}

// A dialog the Agent's own click opens: the click is given up on, the dialog
// answered, and the page is as before but for that.
func TestActOpensDialog(t *testing.T) {
	open(t)
	eval(t, "b.onclick=()=>{window.said=confirm('sure?')}")
	asked := make(chan *Dialog, 1)
	if err := OnDialog(view, func(d *Dialog) bool { asked <- d; return true }, nil); err != nil {
		t.Fatal(err)
	}
	defer OnDialog(view, nil, nil)
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan error, 1)
	go func() { _, err := Act(ctx, view, browserctl.Command{Op: "click", Selector: "#b"}, ""); over <- err }()
	d := <-asked
	cancel()
	select {
	case err := <-over:
		if err == nil {
			t.Error("the click ended behind the dialog")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the click hangs")
	}
	d.Answer(true, "")
	time.Sleep(200 * time.Millisecond)
	if v := eval(t, "return window.said"); v != true {
		t.Error("answer:", v)
	}
	if r := act(t, browserctl.Command{Op: "click", Selector: "#i"}); r["input"] != "native" || r["inputNote"] != nil {
		t.Error("the next click:", r)
	}
}

func TestDialog(t *testing.T) {
	open(t)
	asked := make(chan *Dialog, 4)
	if err := OnDialog(view, func(d *Dialog) bool { asked <- d; return true }, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		code   string
		accept bool
		want   any
	}{{"return prompt('name?','x')", true, "typed"}, {"return prompt('name?','x')", false, nil}, {"return confirm('ok?')", true, true}, {"return confirm('ok?')", false, false}, {"alert('hi');return 1", true, 1.0}} {
		got := make(chan any, 1)
		go func() { got <- eval(t, c.code) }()
		d := <-asked
		if !strings.Contains(c.code, d.Kind) || d.Message == "" || (d.Kind == "prompt") != (d.Default == "x") {
			t.Errorf("%s: %+v", c.code, d)
		}
		time.Sleep(100 * time.Millisecond)
		d.Answer(c.accept, "typed")
		d.Answer(false, "again")
		if v := <-got; v != c.want {
			t.Errorf("%s: %v, want %v", c.code, v, c.want)
		}
	}
	OnDialog(view, nil, nil)
}

func TestDownload(t *testing.T) {
	dir := t.TempDir()
	for _, page := range []string{"/big", "/norange"} {
		t.Run(page, func(t *testing.T) {
			open(t)
			path := filepath.Join(dir, strings.Trim(page, "/"))
			began := make(chan Transfer, 1)
			over := make(chan error, 4)
			if err := WatchDownloads(view, func(p string, err error) { t.Log("ended", err); over <- err }); err != nil {
				t.Fatal(err)
			}
			defer view.Page().OnWillDownload(func(e *mygo.DownloadEvent) { e.Path = path; began <- Starting(view, path) })()
			defer view.Page().OnDownloadDone(func(d *mygo.Download) { t.Log("mygo done", d.Err); over <- d.Err })()
			go view.Page().LoadURL(site.URL + page)
			tr := <-began
			if tr == nil {
				t.Fatal("no transfer")
			}
			time.Sleep(400 * time.Millisecond)
			if done, _ := tr.Progress(); done <= 0 {
				t.Error("no progress")
			}
			if err := tr.Pause(); err != nil {
				t.Fatal("pause:", err)
			}
			select {
			case err := <-over:
				t.Fatal("ended when paused:", err)
			case <-time.After(300 * time.Millisecond):
			}
			if err := tr.Resume(); err != nil {
				t.Fatal("resume:", err)
			}
			want := big
			if page == "/norange" {
				want = bytes.Repeat(big[:100<<10], 20)
			}
			select {
			case err := <-over:
				data, rerr := os.ReadFile(path)
				if err != nil || rerr != nil || !bytes.Equal(data, want) {
					t.Errorf("%v %v: %d bytes of %d", err, rerr, len(data), len(want))
				}
			case <-time.After(15 * time.Second):
				t.Fatal("did not end")
			}
			go view.Page().LoadURL(site.URL + page + "?2")
			tr = <-began
			time.Sleep(200 * time.Millisecond)
			if err := tr.Cancel(); err != nil {
				t.Error("cancel:", err)
			}
			if err := <-over; !errors.Is(err, ErrCanceled) {
				t.Error("canceled:", err)
			}
			if _, err := os.Stat(path); err == nil {
				t.Error("the canceled file is still there")
			}
			time.Sleep(300 * time.Millisecond)
		})
	}
}

func TestNetwork(t *testing.T) {
	open(t)
	if err := RecordNetwork(view); err != nil {
		t.Fatal(err)
	}
	open(t)
	if err := KeepBodies(t.Context(), view, true); err != nil {
		t.Fatal(err)
	}
	eval(t, `await (await fetch('/api',{method:'POST',headers:{'X-Ask':'q',Authorization:'Bearer t'},body:'hello'})).text()
const x=new XMLHttpRequest();x.open('GET','/api?x');x.send();await new Promise(r=>x.onloadend=r)
const s=document.createElement('script');s.src='/s.js';document.head.append(s);await new Promise(r=>s.onload=r)`)
	time.Sleep(300 * time.Millisecond)
	header := func(list []Header, name string) string {
		for _, h := range list {
			if strings.EqualFold(h.Name, name) {
				return h.Value
			}
		}
		return ""
	}
	seen := map[string]bool{}
	for _, r := range Requests(view) {
		b, err := ResponseBody(t.Context(), view, r)
		switch {
		case strings.HasSuffix(r.URL, "/api"):
			seen["fetch"] = r.Method == "POST" && r.Status == 200 && header(r.Sent, "X-Ask") == "q" && header(r.Received, "X-Reply") == "yes" &&
				err == nil && b.Truncated && len(b.Text) == MaxBody
		case strings.HasSuffix(r.URL, "/api?x"):
			seen["xhr"] = r.Method == "GET" && err == nil && strings.HasPrefix(b.Text, `{"method":"GET"`)
		case strings.HasSuffix(r.URL, "/s.js"):
			seen["script"] = r.Kind() == "script" && err == nil && b.Text == "window.loaded=1"
		case r.Kind() == "document":
			seen["document"] = r.Status == 200 && err == nil && strings.Contains(b.Text, "<button id=b")
		}
	}
	for _, kind := range []string{"fetch", "xhr", "script", "document"} {
		if !seen[kind] {
			t.Errorf("%s: %+v", kind, Requests(view))
		}
	}
	StopNetwork(view)
	if len(Requests(view)) != 0 {
		t.Error("requests stay after the recording")
	}
}
