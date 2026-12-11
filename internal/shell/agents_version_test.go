package shell

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestAgentVersionLine(t *testing.T) {
	for _, c := range []struct {
		st   agents.Status
		want string
	}{
		{agents.Status{Version: "0.177.0", Latest: "0.177.0"}, "当前 0.177.0 · 已是最新"},
		{agents.Status{Version: "0.176.0", Latest: "0.177.0"}, "当前 0.176.0 · 最新 0.177.0"},
		{agents.Status{Version: "2.1.3"}, "当前 2.1.3"},
		{agents.Status{Latest: "1.0.0"}, "当前版本未知 · 最新 1.0.0"},
	} {
		if got := agentVersionLine(c.st); got != c.want {
			t.Errorf("agentVersionLine(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}

// The market plugin's own sidebar entry stands for the market: 更多 does
// not list 插件市场 twice.
func TestMorePagesOneMarket(t *testing.T) {
	s, _ := newShell(t)
	count := func() int {
		n := 0
		for _, m := range s.morePages() {
			if len(m.title) >= len("插件市场") && m.title[:len("插件市场")] == "插件市场" {
				n++
			}
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("without the market plugin: %d 插件市场 entries", n)
	}
	market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[]}`
	s.Register(marketPlugin, sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(market)})
	s.Register(marketPlugin, sidecar.Contribution{ID: "market-nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"market-nav","type":"sidebar_item","title":"插件市场","icon":"puzzle","viewId":"market"}`)})
	s.mu.Lock()
	s.plugins = []host.Installed{{Name: marketPlugin, Version: "0.1.0", Sidecar: "bin/dovetail", Capabilities: []string{"settings_page", "sidebar_item", "plugin_install"}}}
	s.sidecars = map[string]sidecar.Status{marketPlugin: {State: sidecar.Running}}
	s.mu.Unlock()
	if n := count(); n != 1 {
		t.Fatalf("with the market plugin: %d 插件市场 entries", n)
	}
}
