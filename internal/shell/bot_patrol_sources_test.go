package shell

import (
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

func TestPatrolSourcesInBotDialog(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1400)
	autoBot(t, s, "writer", "编辑")
	src, err := s.App.SaveIssueSource(issues.SourceConfig{Provider: issues.ProviderGitHub, Label: "app", Target: "acme/app"}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.profiles) > 0 })
	openBotPage(s, "writer")
	until(t, tt, s, func() bool { _, ok := s.bots.convs[s.page]; return ok && !s.bots.loading })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("编辑设定与记忆")
	until(t, tt, s, func() bool { return s.bots.dialog != nil && !s.bots.dialog.busy })
	click("Bot 管理 · 巡视")
	if tt.HasText("巡视还能读") {
		t.Fatal("sources shown while the patrol is off")
	}
	click("主动巡视")
	click("GitHub acme/app")
	s.mu.Lock()
	s.bots.dialog.patrolSrc.commands = "git status\n\ngh pr list"
	s.mu.Unlock()
	tt.Frame()
	click("保存巡视设置")
	until(t, tt, s, func() bool { return s.bots.dialog == nil || !s.bots.dialog.busy })
	p, err := s.App.BotPatrol("writer")
	if err != nil || !p.On || !slices.Equal(p.GitHub, []string{src.ID}) || !slices.Equal(p.Commands, []string{"git status", "gh pr list"}) {
		t.Fatalf("%+v %v", p, err)
	}
}
