package shell

import (
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
)

// Every collapsible group and prefRow the settings pages draw is reachable
// from the settings search, and every target the search holds is drawn and
// highlighted when its command runs.
func TestSettingsSearchCoversEverySetting(t *testing.T) {
	t.Run("default pages", func(t *testing.T) {
		checkSettingsSearch(t, nil)
	})
	t.Run("conditional rows", func(t *testing.T) {
		checkSettingsSearch(t, func(s *Shell) {
			s.settings.WebSearch.Kind = "tavily"
			s.settings.NetworkProxy.Mode = "manual"
			s.settings.Editor.AutoSave = true
			s.settings.Editor.FormatOnSave = true
			s.settings.Notifications.Sound = app.NotificationSoundTwoTone
			s.Updater = &fakeUpdater{}
			s.recovery.store = &app.RecoveryStore{}
			s.links.targets = []hostlink.Target{{Kind: "ssh", Name: "example"}}
			s.links.selected = s.links.targets[0]
		})
	})
}

func checkSettingsSearch(t *testing.T, setup func(*Shell)) {
	t.Helper()

	// The pages draw with a settled executor list, so no background
	// detection changes the rows halfway through.
	settle := func(s *Shell) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.agents.report = &agents.Report{}
		s.page = PageSettings
		s.prefs.tab = 0
		s.prefs.open = map[string]bool{}
		s.prefs.proxyDraft = appProxyDraft{}
		if setup != nil {
			setup(s)
		}
	}

	assertDrawnRowsIndexed(t, settle)
	assertIndexTargetsHighlight(t, settle)
}

func assertDrawnRowsIndexed(t *testing.T, settle func(*Shell)) {
	t.Helper()
	s, tt := newShell(t)
	settle(s)
	tabs := s.settingsTabs()
	observed := map[string]string{}
	defer func() { settingTrace = nil }()

	for tab := range tabs {
		var events []struct{ event, key, label string }
		settingTrace = func(event, key, label string) {
			if event == "group" || event == "row" {
				events = append(events, struct{ event, key, label string }{event, key, label})
			}
		}
		opened := map[string]bool{}
		for round := 0; round < 6; round++ {
			events = nil
			s.mu.Lock()
			s.page, s.prefs.tab = PageSettings, tab
			s.mu.Unlock()
			tt.Frame()
			changed := false
			s.mu.Lock()
			if s.prefs.open == nil {
				s.prefs.open = map[string]bool{}
			}
			for _, e := range events {
				if e.event != "group" || e.key == "" || opened[e.key] {
					continue
				}
				opened[e.key] = true
				if !s.prefs.open[e.key] {
					s.prefs.open[e.key] = true
					changed = true
				}
			}
			s.mu.Unlock()
			if !changed {
				break
			}
		}
		for _, e := range events {
			if e.key == "" {
				continue // an unlabeled action row, such as a form's buttons
			}
			observed[tabs[tab].label+":"+e.key] = e.label
		}
	}

	s.mu.Lock()
	cmds := s.settingCommands()
	s.mu.Unlock()
	indexed := map[string]bool{}
	for _, cmd := range cmds {
		if strings.HasPrefix(cmd.key, "pref:") {
			indexed[strings.TrimPrefix(cmd.key, "pref:")] = true
		}
	}
	for key, label := range observed {
		if !indexed[key] {
			t.Errorf("setting row/group %q (%q) is drawn but not in settingCommands", label, key)
		}
	}
}

func assertIndexTargetsHighlight(t *testing.T, settle func(*Shell)) {
	t.Helper()
	s, tt := newShell(t)
	settle(s)
	revealed := map[string]bool{}
	settingTrace = func(event, key, label string) {
		if event == "reveal" && key != "" {
			revealed[key] = true
		}
	}
	defer func() { settingTrace = nil }()

	s.mu.Lock()
	cmds := s.settingCommands()
	s.mu.Unlock()
	checked := 0
	for _, cmd := range cmds {
		if !strings.HasPrefix(cmd.key, "pref:") {
			continue
		}
		_, target, ok := strings.Cut(strings.TrimPrefix(cmd.key, "pref:"), ":")
		if !ok || target == "" {
			continue // a page entry, not a row
		}
		revealed = map[string]bool{}
		s.mu.Lock()
		cmd.run()
		s.mu.Unlock()
		for range 4 {
			tt.Frame()
		}
		if !revealed[target] {
			t.Errorf("search target %q (%q) did not highlight when jumped to", target, cmd.title)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no setting row targets were checked")
	}
}

// The pages say nothing under a setting's name, so the words people knew a
// setting by are kept for the search alone.
func TestSettingsSearchKeepsUnshownWords(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	for query, want := range map[string]string{
		"按工作区":             "用量",
		"YAML":             "导入与导出",
		"不透明窗口":            "窗口材质",
		"停用界面动画":           "减少动效",
		"diff 代码区块":        "代码字体",
		"keybindings.json": "窗口快捷键",
	} {
		found := false
		for _, cmd := range matchCommands(s.settingCommands(), query) {
			found = found || cmd.title == want
		}
		if !found {
			t.Errorf("searching %q does not find %q", query, want)
		}
	}
}
