package shell

import (
	"encoding/json"
	"strings"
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
		{agents.Status{Latest: "1.0.0"}, "已安装 · 最新 1.0.0"},
	} {
		if got := agentVersionLine(c.st); got != c.want {
			t.Errorf("agentVersionLine(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}

// The sidebar's head has one 插件 row: the market plugin's own entry when
// it adds one, which 更多 then does not list again.
func TestMorePagesOneMarket(t *testing.T) {
	s, _ := newShell(t)
	count := func() int {
		n := 0
		for _, m := range append(s.morePages(), s.pluginPages()...) {
			if strings.HasPrefix(m.title, "插件市场") {
				n++
			}
		}
		return n
	}
	s.mu.Lock()
	if n, nav := count(), s.marketNav(); n != 0 || nav != nil {
		t.Fatalf("without the market plugin: %d 插件市场 entries under 更多, head entry %v", n, nav)
	}
	s.mu.Unlock()
	market := `{"id":"market","type":"settings_page","title":"插件市场","submit":false,"sections":[]}`
	s.Register(marketPlugin, sidecar.Contribution{ID: "market", Type: "settings_page", Raw: json.RawMessage(market)})
	s.Register(marketPlugin, sidecar.Contribution{ID: "market-nav", Type: "sidebar_item", Raw: json.RawMessage(`{"id":"market-nav","type":"sidebar_item","title":"插件市场","icon":"puzzle","viewId":"market"}`)})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins = []host.Installed{{Name: marketPlugin, Version: "0.1.0", Sidecar: "bin/dovetail", Capabilities: []string{"settings_page", "sidebar_item", "plugin_install"}}}
	s.sidecars = map[string]sidecar.Status{marketPlugin: {State: sidecar.Running}}
	if n, nav := count(), s.marketNav(); n != 0 || nav == nil {
		t.Fatalf("with the market plugin: %d 插件市场 entries under 更多, head entry %v", n, nav)
	}
}
