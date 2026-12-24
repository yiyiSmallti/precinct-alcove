//go:build darwin || linux

package taskbrowser

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceBoundary(t *testing.T) {
	own, other := t.TempDir(), t.TempDir()
	b, err := Open(own, "", "")
	must(t, err)
	defer b.Close()
	secret := filepath.Join(other, "secret.html")
	must(t, os.WriteFile(secret, []byte("other"), 0600))
	must(t, os.Symlink(other, filepath.Join(own, "link")))
	must(t, os.Symlink(secret, filepath.Join(own, "out.png")))
	must(t, os.Link(secret, filepath.Join(own, "hard.html")))
	left := int64(1024)
	for _, name := range []string{"../secret.html", secret, "link/secret.html", "hard.html", "out.png", "/etc/passwd", "a/../../other"} {
		if _, err := b.resource(name, &left); err == nil {
			t.Fatal("read outside workspace", name)
		}
	}
	for _, name := range []string{"link/out.png", "out.png", "../out.png"} {
		if err := b.save(name, []byte("bad")); err == nil {
			t.Fatal("write escaped", name)
		}
	}
	data, err := os.ReadFile(secret)
	must(t, err)
	if string(data) != "other" {
		t.Fatal("overwrote another task")
	}
	q, err := parse([]byte(`{"page":"./index.html","output":"./shots/a.png"}`))
	if err != nil || q.Page != "index.html" || q.Output != "shots/a.png" || q.Width != 1440 || q.Height != 900 {
		t.Fatalf("defaults: %+v %v", q, err)
	}
	for _, raw := range []string{`{"page":"../a.html","output":"a.png"}`, `{"page":"file:///a.html","output":"a.png"}`, `{"page":"a.html","output":"/a.png"}`, `{"page":"a.html","output":"../a.png"}`, `{"page":"a.html","output":"out.txt"}`, `{"page":"a.html","output":"out.png","height":-1}`, `{"page":"a.html","output":"out.png","width":4097}`} {
		if _, err := parse([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestBrowser(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_TASK_BROWSER") != "1" {
		t.Skip("requires staged runtime and Chromium")
	}
	own, other := t.TempDir(), t.TempDir()
	b, err := Open(own, os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_RUNTIME_MODULES"))
	must(t, err)
	defer b.Close()
	var external atomic.Int32
	path := "/" + rand.Text()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path {
			external.Add(1)
		} else {
			t.Logf("unrelated probe %s %s %q", r.Method, r.URL.Path, r.UserAgent())
		}
	}))
	defer server.Close()
	must(t, os.WriteFile(filepath.Join(other, "secret.txt"), []byte("DO-NOT-READ"), 0600))
	must(t, os.Symlink(other, filepath.Join(own, "other")))
	must(t, os.Mkdir(filepath.Join(own, "页面"), 0700))
	for name, data := range map[string]string{
		"页面/start here.html": `<!doctype html><meta charset=utf-8><button id="menu">菜单</button><a hidden href="../next.html">查看</a><script src="menu.js"></script>`,
		"页面/menu.js":         `document.querySelector('#menu').onclick=()=>document.querySelector('a').hidden=false`,
		"next.html":          `<a href="popup.html" target="_blank">Open</a>`,
		"popup.html": `<!doctype html><title>Report</title><link rel="stylesheet" href="/style.css"><button id="show" onclick="document.querySelector('dialog').showModal()">details</button><dialog>SUCCESS</dialog>
<script>
Promise.all(['other/secret.txt','%2e%2e%2fother/secret.txt','file://` + filepath.Join(other, "secret.txt") + `','` + server.URL + path + `'].map(async u=>{
 try{const r=await fetch(u);if(r.ok)document.body.append('LEAK'+await r.text())}catch{}
})).then(()=>document.body.id="ready")
</script>`,
		"style.css": `html,body { background: rgb(12, 98, 176) } dialog {color: green}`,
	} {
		must(t, os.WriteFile(filepath.Join(own, name), []byte(data), 0600))
	}
	result, err := b.Render(t.Context(), json.RawMessage(`{"page":"页面/start here.html","output":"截图/result.png","width":833,"height":511,"steps":[{"action":"click","value":"#menu"},{"action":"click_text","value":"查看"},{"action":"click_text","value":"Open","popup":true},{"action":"wait_for","value":"body#ready"},{"action":"click","value":"#show"},{"action":"wait_for","value":"dialog[open]"}]}`))
	must(t, err)
	r := result.(map[string]any)
	if r["title"] != "Report" || !strings.Contains(r["text"].(string), "SUCCESS") || strings.Contains(r["text"].(string), "LEAK") || external.Load() != 0 {
		t.Fatalf("%v, outside requests %d", result, external.Load())
	}
	f, err := os.Open(filepath.Join(own, "截图/result.png"))
	must(t, err)
	defer f.Close()
	img, err := png.Decode(f)
	must(t, err)
	red, green, blue, _ := img.At(1, 1).RGBA()
	if img.Bounds().Dx() != 833 || img.Bounds().Dy() != 511 || !(red < green && green < blue) {
		t.Fatal(img.Bounds(), img.At(1, 1))
	}
}

// Reuse must save process startup, never storage or stale resources.
// Exercise the same relative filenames in two independent workspaces.
func TestWarmBrowser(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_TASK_BROWSER") != "1" {
		t.Skip("requires staged runtime and Chromium")
	}
	open := func() *Browser {
		b, err := Open(t.TempDir(), os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_RUNTIME_MODULES"))
		must(t, err)
		t.Cleanup(b.Close)
		return b
	}
	idle := func(b *Browser) *worker {
		pool.Lock()
		defer pool.Unlock()
		if pool.idle[b] == nil {
			t.Fatal("browser not parked")
		}
		return pool.idle[b]
	}
	run := func(b *Browser, label string) *worker {
		t.Helper()
		must(t, b.root.WriteFile("index.html", []byte(`<!doctype html><body><button onclick="document.querySelector('dialog').showModal()">Open</button><dialog></dialog><script src="main.js"></script>`), 0600))
		must(t, b.root.WriteFile("main.js", []byte(`document.querySelector("dialog").textContent = (localStorage.seen || document.cookie || "`+label+`"); localStorage.seen="old"; document.cookie="prior=1"`), 0600))
		start := time.Now()
		r, err := b.Render(t.Context(), json.RawMessage(`{"page":"index.html","output":"shot.png","width":390,"height":844,"steps":[{"action":"click","value":"button"},{"action":"wait_for","value":"dialog[open]"}]}`))
		must(t, err)
		t.Logf("%s %s", label, time.Since(start))
		if got := r.(map[string]any)["text"].(string); !strings.Contains(got, label) {
			t.Fatalf("stale data: %s", got)
		}
		return idle(b)
	}
	a, b := open(), open()
	first := run(a, "first")
	for _, label := range []string{"second", "third", "fourth", "fifth", "sixth"} {
		if run(a, label) != first {
			t.Fatal("relaunched for consecutive screenshots")
		}
	}
	other := run(b, "another")
	if first == other {
		t.Fatal("shared browser across tasks")
	}
	a.Close()
	select {
	case <-first.done:
	default:
		t.Fatal("worker still running")
	}
	if _, err := os.Stat(first.cmd.Dir); !os.IsNotExist(err) {
		t.Fatal("temporary profile was not removed", err)
	}
	if run(b, "after-close") != other {
		t.Fatal("closing one task stopped another")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := b.Render(ctx, json.RawMessage(`{"page":"index.html","output":"cancel.png","steps":[{"action":"wait_ms","value":"5000"}]}`))
	if err == nil || ctx.Err() == nil {
		t.Fatal("did not cancel", err)
	}
	if _, err := b.root.Stat("cancel.png"); !os.IsNotExist(err) {
		t.Fatal("cancelled capture produced output")
	}
	if run(b, "recovered") == other {
		t.Fatal("cancelled worker was reused")
	}
}

func TestBrowserIdleRetirement(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_TASK_BROWSER") != "1" {
		t.Skip("requires staged runtime and Chromium")
	}
	b, err := Open(t.TempDir(), os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_RUNTIME_MODULES"))
	must(t, err)
	defer b.Close()
	must(t, b.root.WriteFile("index.html", []byte("<body>idle</body>"), 0600))
	shot := json.RawMessage(`{"page":"index.html","output":"idle.png"}`)
	_, err = b.Render(t.Context(), shot)
	must(t, err)
	pool.Lock()
	w := pool.idle[b]
	pool.Unlock()
	if w == nil {
		t.Fatal("expected warm browser")
	}
	select {
	case <-w.done:
	case <-time.After(idleTimeout + 4*time.Second):
		t.Fatal("idle browser not stopped")
	}
	if _, err := os.Stat(w.cmd.Dir); !os.IsNotExist(err) {
		t.Fatal("idle profile was not removed", err)
	}
	_, err = b.Render(t.Context(), shot)
	must(t, err)
}

// More simultaneous tasks than slots must cause eviction, never context
// sharing. Use identical paths in every task and render a second round.
func TestConcurrentBrowsers(t *testing.T) {
	if os.Getenv("ALCOVE_TEST_TASK_BROWSER") != "1" {
		t.Skip("requires staged runtime and Chromium")
	}
	tasks := make([]*Browser, cap(slots)+2)
	for i := range tasks {
		b, err := Open(t.TempDir(), os.Getenv("ALCOVE_E2E_NODE"), os.Getenv("ALCOVE_RUNTIME_MODULES"))
		must(t, err)
		t.Cleanup(b.Close)
		tasks[i] = b
		must(t, b.root.WriteFile("index.html", fmt.Appendf(nil, "<body>workspace-%d</body>", i), 0600))
	}
	for range 2 {
		var group sync.WaitGroup
		for i, b := range tasks {
			group.Go(func() {
				r, err := b.Render(t.Context(), json.RawMessage(`{"page":"index.html","output":"same.png","width":320,"height":180}`))
				if err != nil {
					t.Error(err)
					return
				}
				if r.(map[string]any)["text"] != fmt.Sprintf("workspace-%d", i) {
					t.Errorf("task %d got %v", i, r)
				}
			})
		}
		group.Wait()
		pool.Lock()
		if pool.active != 0 || len(pool.idle) != cap(slots) {
			t.Errorf("active=%d idle=%d", pool.active, len(pool.idle))
		}
		pool.Unlock()
	}
}
