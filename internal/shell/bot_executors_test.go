package shell

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// The menu stays reachable even with no grants. Native and managed modes
// are separate grants, and adding a contact must not replace either one.
func TestBotPageTicksExecutors(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	autoBot(t, s, "helper", "小助手")
	s.mu.Lock()
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
		{Kind: "codex", Title: "Codex", Mode: "managed", Ready: true},
		{Kind: "codex-native", Title: "Codex", Mode: "native", Ready: true},
		{Kind: "pi", Title: "Pi", Ready: false},
	}
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.profiles) > 0 })
	openBotPage(s, "helper")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v, texts: %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	check := func(assign, exec []string) {
		t.Helper()
		until(t, tt, s, func() bool {
			return !s.botChatState(s.page).savingAccess && !s.bots.loading
		})
		b, err := s.App.Bots.Get("helper")
		if err != nil || !slices.Equal(b.Permissions.Assign, assign) || !slices.Equal(b.Hands.Executors, exec) {
			t.Fatalf("saved assignments %v, executors %v, error %v", b.Permissions.Assign, b.Hands.Executors, err)
		}
	}
	const add = "添加 Bot 或运行时"
	click(add)
	if !tt.HasText("能用的") || !tt.HasText("可派卡的 Bot") || tt.HasText("Pi") || !tt.HasText("Codex · 本机") {
		t.Fatalf("wrong choices: %v", tt.Texts())
	}
	shot(t, tt, "bot-add")
	click("Codex · 本机")
	check(nil, []string{"codex-native"})
	click(add)
	// Loom and Index also label sidebar buttons. Choose in the open menu.
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	check([]string{"maker"}, []string{"codex-native"})
	click(add)
	click("Codex · 托管")
	check([]string{"maker"}, []string{"codex-native", "codex"})
	openBotPage(s, "helper")
	check([]string{"maker"}, []string{"codex-native", "codex"})
	shot(t, tt, "bot-grants")
	click("移除 Bot · Loom")
	check(nil, []string{"codex-native", "codex"})
	// A missing native mode keeps its own removal and installation row.
	s.mu.Lock()
	s.availRuntimes[2].Ready = false
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("未安装 ·") || !tt.HasText("安装") || tt.HasText("托管 · 本机") {
		t.Fatalf("missing native runtime: %v", tt.Texts())
	}
	click("移除 Codex · 本机")
	check(nil, []string{"codex"})
	click("移除 Codex · 托管")
	check(nil, nil)
	click(add)
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	check(nil, []string{"index"})
}
