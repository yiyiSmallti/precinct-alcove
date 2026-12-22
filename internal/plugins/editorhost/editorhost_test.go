package editorhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, cfg Config) *Session {
	t.Helper()
	root := t.TempDir()
	for name, text := range map[string]string{"pkg/ed/index.html": "<!doctype html><body><header>x</header><script>1</script>", "pkg/ed/a.js": "1", "secret.txt": "no"} {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0700)
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Root, cfg.Entry = filepath.Join(root, "pkg"), "ed/index.html"
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func do(t *testing.T, method, url, body string, head ...string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(head); i += 2 {
		if head[i] == "Host" {
			req.Host = head[i+1]
		}
		req.Header.Set(head[i], head[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestServesOnlyItsPage(t *testing.T) {
	s := start(t, Config{Text: true, Document: []byte("a")})
	code, page, h := do(t, "GET", s.URL(), "")
	if code != 200 || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal(code, h)
	}
	if at := strings.Index(page, "/bridge.js"); at < 0 || at > strings.Index(page, "<body>") {
		t.Error("the API is not there before the page's scripts:", page)
	}
	origin := "http://" + s.host
	for _, c := range []struct {
		url  string
		head []string
	}{
		{origin + "/files/ed/index.html", nil},
		{origin + "/" + strings.Repeat("0", 48) + "/document", nil},
		{s.Base() + "files/../../secret.txt", nil},
		{s.Base() + "files/%2e%2e/secret.txt", nil},
		{s.Base() + "files/ed", nil},
		{s.Base() + "document", []string{"Host", "evil.example"}},
		{s.Base() + "document", []string{"Origin", "http://evil.example"}},
	} {
		if code, body, _ := do(t, "GET", c.url, "", c.head...); code < 400 {
			t.Errorf("%s %v: %d %q", c.url, c.head, code, body)
		}
	}
}

func TestEdits(t *testing.T) {
	s := start(t, Config{Text: true, Document: []byte("一")})
	edit := s.Base() + "edit?base=1"
	if code, _, _ := do(t, "POST", edit, "二"); code != 200 || !s.Dirty() {
		t.Fatal(code)
	}
	doc, rev := s.Content()
	do(t, "POST", edit, "三")
	if s.MarkSaved(rev) || !s.Dirty() || string(doc) != "二" {
		t.Error("what was typed during the save counts as saved")
	}
	if code, body, _ := do(t, "POST", edit, "\xff"); code != 400 || strings.TrimSpace(body) != "invalid_text" {
		t.Error(code, body)
	}
	s.Replace([]byte("磁盘"))
	if code, body, _ := do(t, "POST", edit, "四"); code != 409 || strings.TrimSpace(body) != "conflict" || s.Dirty() {
		t.Error(code, body)
	}
	raw := start(t, Config{Document: []byte{0, 255}, ReadOnly: true})
	if _, body, _ := do(t, "GET", raw.Base()+"document", ""); body != "\x00\xff" {
		t.Errorf("%q", body)
	}
	if code, _, _ := do(t, "POST", raw.Base()+"edit?base=1", "x"); code != 403 || raw.Dirty() {
		t.Error("a read-only document was edited")
	}
	if _, err := New(Config{Text: true, Document: []byte{255}, Root: t.TempDir()}); err == nil {
		t.Error("bytes opened as text")
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Error("waits for a page that is not running:", err)
	}
}

// The page's API against the real server, run by Node with the few things
// of a browser's it uses.
const page = `
const [,, base, code] = process.argv
const ctl = []
globalThis.addEventListener = () => {}
globalThis.document = { currentScript: { src: base + 'bridge.js' }, documentElement: { classList: { toggle() {} }, style: {} } }
globalThis.window = globalThis
const src = await (await fetch(base + 'bridge.js')).text()
;(0, eval)(src)
const lines = (a) => a.split('\n')
const s = await alcove.document.session({ debounceMs: 100000,
  merge: (from, outside, mine) => outside + mine.slice(from.length) })
let replaced = ''
s.onReplace((v) => { replaced = v })
const wait = async (ok) => { for (let i = 0; i < 400; i++) { if (ok()) return; await new Promise((r) => setTimeout(r, 10)) } throw new Error('timed out: ' + s.value) }
s.change('abc+mine')          // kept here until the save asks for it
console.log('ready')
await wait(() => replaced !== '')
console.log('merged ' + s.value)
await new Promise((r) => setTimeout(r, 30000))
`

func TestBridgeSession(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node to run the page's script")
	}
	s := start(t, Config{Text: true, Document: []byte("abc")})
	script := filepath.Join(t.TempDir(), "page.mjs")
	if err := os.WriteFile(script, []byte(page), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, script, s.Base())
	cmd.Stderr = os.Stderr
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	said := make(chan string, 4)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := out.Read(buf)
			if n > 0 {
				said <- strings.TrimSpace(string(buf[:n]))
			}
			if err != nil {
				close(said)
				return
			}
		}
	}()
	next := func(want string) {
		t.Helper()
		select {
		case got := <-said:
			if got != want {
				t.Fatalf("page said %q, want %q", got, want)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("page says nothing, want", want)
		}
	}
	next("ready")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if doc, _ := s.Content(); string(doc) != "abc+mine" {
		t.Fatalf("saved %q", doc)
	}
	s.Replace([]byte("ABC"))
	next("merged ABC")
}

func TestActions(t *testing.T) {
	var got []string
	s := start(t, Config{Text: true, ReadOnly: true, Action: func(name string, payload json.RawMessage) error {
		if name == "fail" {
			return errors.New("没有保存")
		}
		got = append(got, name+string(payload))
		return nil
	}})
	for _, c := range []struct {
		name, body string
		code       int
	}{
		{"save", `{"a":1}`, 200}, {"fail", `{}`, 502}, {"save", `{`, 400}, {"", `{}`, 404}, {"a%20b", `{}`, 404},
		{"save", `"` + strings.Repeat("x", maxAction) + `"`, 413},
	} {
		if code, body, _ := do(t, "POST", s.Base()+"action?name="+c.name, c.body); code != c.code || c.code == 502 && !strings.Contains(body, "没有保存") {
			t.Errorf("%q: %d %q, want %d", c.name, code, body, c.code)
		}
	}
	if len(got) != 1 || got[0] != `save{"a":1}` {
		t.Errorf("the sidecar got %q", got)
	}
	if code, _, _ := do(t, "POST", s.Base()+"action?name=save", `{}`, "Origin", "http://evil.example"); code < 400 {
		t.Error("another site's page reached the sidecar")
	}
	if code, _, _ := do(t, "POST", start(t, Config{Text: true}).Base()+"action?name=save", `{}`); code != 404 {
		t.Error("an editor's page has actions")
	}
}
