package shell

import (
	"slices"
	"testing"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestBotPageTicksExecutors: a bot whose bot.json is here lists the
// executors ready on this device under 能用的; a click on one gives its
// hands that executor, a second click takes it away again, and both reach
// bot.json.
func TestBotPageTicksExecutors(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	autoBot(t, s, "mason", "Mason")
	s.mu.Lock()
	s.availRuntimes = []alrt.ProviderInfo{
		{Kind: alrt.KindIndex, Title: "Index", Builtin: true, Ready: true},
		{Kind: "codex", Title: "Codex", Ready: true},
		{Kind: "codex-native", Title: "Codex", Mode: "native", Ready: true},
		{Kind: "pi", Title: "Pi", Ready: false},
	}
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.profiles) > 0 })
	openBotPage(s, "mason")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	tt.Frame()

	if !tt.HasText("能用的") || !tt.HasText("Codex") {
		t.Fatalf("no executors to tick; texts: %v", tt.Texts())
	}
	if tt.HasText("Pi") {
		t.Fatalf("an executor not ready here is offered; texts: %v", tt.Texts())
	}
	executors := func() []string {
		b, err := s.App.Bots.Get("mason")
		if err != nil {
			t.Fatal(err)
		}
		return b.Hands.Executors
	}

	if err := tt.Click("Codex"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return slices.Equal(executors(), []string{"codex"}) && !s.bots.loading })
	tt.Frame()
	if err := tt.Click("Codex"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(executors()) == 0 && !s.bots.loading })
}
