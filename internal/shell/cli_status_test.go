package shell

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCLIUsagePageAndBar(t *testing.T) {
	d := t.TempDir()
	t.Setenv("CODEX_HOME", d)
	t.Setenv("CLAUDE_CONFIG_DIR", d)
	if err := os.Mkdir(filepath.Join(d, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "sessions", "one.jsonl"), []byte(`{"type":"turn_context","payload":{"model":"gpt-5.5"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, tt := newShell(t)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("账号与额度")
	if !tt.HasText("添加 Claude 账号") || !tt.HasText("添加 Codex 账号") {
		t.Fatal(tt.Texts())
	}
	click("CLI 费用")
	until(t, tt, s, func() bool { return s.cli.scanned && !s.cli.scanning })
	tt.Frame()
	if !tt.HasText("gpt-5.5") || !tt.HasText("$0.0005") {
		t.Fatal(tt.Texts())
	}
	click("状态栏")
	click("显示任务数")
	until(t, tt, s, func() bool { return !s.cli.saving })
	c, err := s.App.CLI.Read()
	if err != nil || !c.Hidden["任务数"] || c.Hidden["额度"] {
		t.Fatal(c, err)
	}
}
func TestCLIQuotaCancelAndNoTextTrigger(t *testing.T) {
	s := &Shell{}
	v := &wsView{}
	tk := &taskView{session: &events.Session{Entries: []*events.Entry{{Kind: events.Assistant, Text: "usage limit"}}}}
	tk.meta.Runtime = "codex-native"
	s.quotaStopped(v, tk)
	if s.notice != "" {
		t.Fatal("assistant text triggered switch")
	}
	tk.session.Entries = append(tk.session.Entries, &events.Entry{Kind: events.Notice, Text: "usage limit", IsError: true})
	s.quotaStopped(v, tk)
	if s.notice == "" {
		t.Fatal("missing quota hint")
	}
	r := &quotaRetry{account: cliusage.Account{Provider: cliusage.Codex}, timer: time.AfterFunc(time.Hour, func() {})}
	s.cli.recoveries = map[*taskView]*quotaRetry{tk: r}
	s.cancelQuotaRetry(tk)
	if len(s.cli.recoveries) > 0 || r.timer.Stop() {
		t.Fatal("retry still active")
	}
}

func TestCLIAutomaticSwitchAndResumeGuard(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt")
	store := s.App.CLI
	for _, label := range []string{"first", "second"} {
		if err := store.Add(cliusage.Codex, label, label, "synthetic"); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := store.Read()
	a, b := cfg.Accounts[0], cfg.Accounts[1]
	if err := store.Switch(a.Provider, "", a.ID, false); err != nil {
		t.Fatal(err)
	}
	cfg.Resume = true
	if err := store.Preferences(cfg); err != nil {
		t.Fatal(err)
	}
	cfg, _ = store.Read()
	now := time.Now()
	e := &events.Entry{Kind: events.Notice, IsError: true, Text: "usage limit"}
	tk := &taskView{session: &events.Session{Entries: []*events.Entry{e}}}
	tk.meta.Runtime, tk.meta.ID = "codex-native", "chat-1"
	s.mu.Lock()
	v.tasks[tk.meta.ID] = tk
	u := &s.cli
	u.cfg = cfg
	// Never contact a real service in this test.
	u.nextQuery = now.Add(time.Hour)
	u.readings = map[string]cliusage.Reading{
		a.ID: {At: now, Windows: []cliusage.Window{{Used: 100, Reset: now.Add(time.Hour)}}},
		b.ID: {At: now, Windows: []cliusage.Window{{Used: 20, Reset: now.Add(time.Hour)}}},
	}
	r := &quotaRetry{account: a, view: v, notice: e}
	u.recoveries = map[*taskView]*quotaRetry{tk: r}
	s.resolveQuota()
	scheduled := r.timer != nil
	if scheduled {
		tk.session.Entries = append(tk.session.Entries, &events.Entry{Kind: events.User, Text: "new prompt"})
		s.resolveQuota()
	}
	canceled := len(u.recoveries) == 0
	s.cancelQuotaRetry(tk)
	delete(v.tasks, tk.meta.ID)
	s.mu.Unlock()
	if !scheduled || !canceled {
		t.Fatal("reset scheduling or newer turn guard", scheduled, canceled)
	}
	cfg.AutoSwitch = true
	if err := store.Preferences(cfg); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	u.cfg = cfg
	s.resolveQuota()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !u.saving })
	saved, err := store.Read()
	if err != nil || saved.Active[a.Provider] != b.ID {
		t.Fatal(err, saved)
	}
}
