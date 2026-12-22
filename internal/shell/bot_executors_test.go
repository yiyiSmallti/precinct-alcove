package shell

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A bot's box picks the runtime that drives its work, native and managed
// apart; its settings no longer list who it may hand work to.
func TestBotPicksRuntime(t *testing.T) {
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
	check := func(exec ...string) {
		t.Helper()
		until(t, tt, s, func() bool {
			return !s.botChatState(s.page).savingRuntime && !s.bots.loading
		})
		b, err := s.App.Bots.Get("helper")
		if err != nil || !slices.Equal(b.Hands.Executors, exec) {
			t.Fatalf("saved executors %v, error %v", b.Hands.Executors, err)
		}
	}
	if tt.HasText("可交给") || tt.HasText("添加 Bot 或运行时") || !tt.HasText("选择运行时") {
		t.Fatalf("the bot's page: %v", tt.Texts())
	}
	click("运行时")
	if tt.HasText("Pi") || !tt.HasText("Codex · 托管") || !tt.HasText("Codex · 本机") {
		t.Fatalf("wrong choices: %v", tt.Texts())
	}
	shot(t, tt, "bot-runtime-menu")
	click("Codex · 本机")
	check("codex-native")
	tt.Frame()
	if !tt.HasText("交给 Codex · 本机") {
		t.Fatalf("the chip does not name the pick: %v", tt.Texts())
	}
	shot(t, tt, "bot-runtime")
	click("运行时")
	click("Codex · 托管")
	check("codex")

	// Two allowed in the editor stay until one is picked.
	if _, err := s.App.SetBotExecutors("helper", []string{"codex-native", "codex"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	check("codex-native", "codex")
	tt.Frame()
	if !tt.HasText("交给 Codex · 本机、Codex · 托管") {
		t.Fatalf("the chip hides one of two: %v", tt.Texts())
	}
	// One this device has not got is said to be missing, and replaceable.
	s.mu.Lock()
	s.availRuntimes[2].Ready = false
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Codex · 本机（未就绪）") {
		t.Fatalf("a missing runtime reads as ready: %v", tt.Texts())
	}
	click("运行时")
	// The sidebar names Index too: choose in the open menu.
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	check("index")
}
