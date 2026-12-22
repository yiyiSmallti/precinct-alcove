package shell

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// TestPluginWebPage: a plugin's page has an entry in 更多页面 and in the
// palette, is served from its package alone, gets its sidecar's data and
// sends it actions, and ends with the plugin.
func TestPluginWebPage(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	calls := withPlugin(s, "web_page")
	const name = "@precinct/daily"
	s.mu.Lock()
	s.plugins[0].StoreDir = "../../docs/examples/web-page-plugin"
	s.plugins[0].Contributes = &pkg.Contributions{Pages: []pkg.WebPage{{Named: pkg.Named{ID: "home", Title: "番茄钟"}, Entry: "web/index.html"}}}
	s.page = PageAutomations
	opened := 0
	// No system web view in a test: the page is served all the same.
	s.NewWebView = func() (*mygo.WebView, error) { opened++; return nil, nil }
	s.mu.Unlock()
	if err := s.Register(name, sidecar.Contribution{ID: "home", Type: "web_page", Raw: json.RawMessage(`{"id":"home","type":"web_page","data":{"n":1}}`)}); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	openMore(t, tt, "番茄钟")
	id := webPageID(name, "home")
	until(t, tt, s, func() bool { return s.page == id && s.ext.pages[id] != nil && s.ext.pages[id].sess != nil })
	s.mu.Lock()
	w := s.ext.pages[id]
	found := false
	for _, cmd := range s.addExtensionCommands(nil) {
		found = found || cmd.key == id
	}
	s.mu.Unlock()
	if !found {
		t.Error("not in the palette")
	}
	get := func(url string) (int, string) {
		t.Helper()
		res, err := http.Get(url)
		if err != nil {
			return 0, ""
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, page := get(w.sess.URL()); code != 200 || !strings.Contains(page, "bridge.js") {
		t.Fatalf("the page: %d %q", code, page)
	}
	if s.webEditBase(w.sess.URL()) == "" {
		t.Error("the page is not confined to its address")
	}
	if _, data := get(w.sess.Base() + "document"); data != `{"n":1}` {
		t.Errorf("the page's data: %q", data)
	}
	res, err := http.Post(w.sess.Base()+"action?name=save", "application/json", strings.NewReader(`{"a":1}`))
	if err != nil || res.StatusCode != 200 {
		t.Fatal(err, res)
	}
	res.Body.Close()
	if _, got := calls.got(); len(got) != 1 || !strings.Contains(got[0], "save") {
		t.Fatalf("the sidecar got %v", got)
	}

	// Away and back finds the same page; removed, its address is gone.
	s.mu.Lock()
	s.page = PageAutomations
	s.mu.Unlock()
	tt.Frame()
	openMore(t, tt, "番茄钟")
	s.mu.Lock()
	if s.ext.pages[id] != w || opened != 1 {
		t.Errorf("the page started again (%d views)", opened)
	}
	s.plugins = []host.Installed{}
	s.retireWebPages()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.webEditBase(w.sess.URL()) == "" && s.page == PagePlugins })
	until(t, tt, s, func() bool { code, _ := get(w.sess.URL()); return code == 0 })
}
