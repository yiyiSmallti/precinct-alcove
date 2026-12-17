package shell

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestCheckPluginUpdates(t *testing.T) {
	s, tt := newShell(t)
	fake := withPlugin(s, "settings_page")
	raw := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[
       {"fields":[{"type":"text","id":"index","value":"https://example.org/market","help":"1 个插件"},{"id":"refresh","type":"button","label":"刷新"}]},
       {"display":"card","caption":"@precinct/daily\n最新 0.1.0 · 已安装 0.1.0","title":"日常助手","fields":[]}
    ]}`
	if err := s.Register(marketPlugin, sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(raw)}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.page = PagePlugins
	f := s.pluginForm(marketPlugin, *s.settingsPage(marketPlugin, "market"))
	f.dirty = true
	f.values["index"].text = "unfinished"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, actions := fake.got(); return len(actions) == 1 })
	if _, a := fake.got(); a[0] != marketPlugin+"|market|refresh|{}" {
		t.Fatal(a)
	}
	// The first update reports loading. The second can be byte identical
	// to the previous verified result.
	send := func(data string) {
		t.Helper()
		if err := s.Update(marketPlugin, "market", json.RawMessage(data)); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	send(strings.Replace(raw, "1 个插件", "正在读取…", 1))
	if !tt.HasText("正在检查…") || tt.HasText("检查完成，未发现可用更新") {
		t.Fatal(tt.Texts())
	}
	send(raw)
	if !tt.HasText("检查完成，未发现可用更新") {
		t.Fatal(tt.Texts())
	}
	s.mu.Lock()
	f = s.pluginForm(marketPlugin, *s.settingsPage(marketPlugin, "market"))
	keep := f.dirty && f.values["index"].text == "unfinished"
	s.page = pagePlugin + "@precinct/daily"
	s.mu.Unlock()
	if !keep {
		t.Fatal("refresh discarded the market address draft")
	}
	tt.Frame()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := fake.got(); return len(a) == 2 })
	const facts = "最新 0.2.0 · 已安装 0.1.0"
	updated := strings.Replace(strings.Replace(raw, "最新 0.1.0 · 已安装 0.1.0", facts, 1), `"fields":[]`, `"fields":[{"id":"install:@precinct/daily","type":"button","label":"更新","style":"primary"}]`, 1)
	send(updated)
	// The page says the update once, beside the version it replaces.
	const offered = "0.1.0 → 0.2.0 可更新"
	if !tt.HasText(offered) || tt.HasText(facts) || !slices.Contains(tt.Texts(), "更新") {
		t.Fatal(tt.Texts())
	}
	if _, a := fake.got(); len(a) != 2 || a[1] != marketPlugin+"|market|refresh|{}" {
		t.Fatal(a)
	}
	if err := tt.Click("更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { _, a := fake.got(); return len(a) == 3 && !s.forms[marketPlugin+"#market"].busy })
	if _, a := fake.got(); !strings.HasPrefix(a[2], marketPlugin+"|market|install:@precinct/daily|") {
		t.Fatal(a)
	}
	send(strings.Replace(raw, `"fields":[`, `"description":"读取失败，网络不可用","fields":[`, 1))
	if !tt.HasText("读取失败，网络不可用") || tt.HasText("未发现可用更新") {
		t.Fatal(tt.Texts())
	}
	s.Unregister(marketPlugin, "market")
	tt.Frame()
	if tt.HasText(offered) || tt.HasText(facts) || slices.Contains(tt.Texts(), "更新") {
		t.Fatal("stale offer after unregister")
	}
}
