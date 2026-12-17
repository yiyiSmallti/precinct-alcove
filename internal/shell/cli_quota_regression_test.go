package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestQuotaStoppedActualLimitLines(t *testing.T) {
	for _, line := range []string{
		"You've hit your session limit · resets 3pm",
		"You’ve hit your weekly limit · resets Nov 20, 3pm",
		"Claude AI usage limit reached|1700000000",
	} {
		s := &Shell{}
		e := &events.Entry{Kind: events.Notice, IsError: true, Text: line}
		tk := &taskView{session: &events.Session{Entries: []*events.Entry{e}}}
		tk.meta.Runtime = "codex-native"
		s.quotaStopped(&wsView{}, tk)
		if !strings.Contains(s.notice, "用量限制") {
			t.Fatalf("%q was ignored: %q", line, s.notice)
		}
	}
}

func quotaTestShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	s, tt := newShell(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		refreshing := s.cli.refreshing
		s.mu.Unlock()
		if !refreshing {
			return s, tt
		}
		if time.Now().After(deadline) {
			t.Fatal("initial quota check did not settle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func quotaRecoveryFixture(t *testing.T, provider string) (*Shell, *wsView, *taskView, *quotaRetry, *events.Entry) {
	t.Helper()
	s, _ := quotaTestShell(t)
	store := s.App.CLI
	accountID := ""
	if provider == cliusage.Codex {
		accountID = "acct"
	}
	if err := store.Add(provider, "one", accountID, "synthetic"); err != nil {
		t.Fatal(err)
	}
	cfg, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Switch(provider, "", cfg.Accounts[0].ID, false); err != nil {
		t.Fatal(err)
	}
	cfg, err = store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg.Resume = true
	if err := store.Preferences(cfg); err != nil {
		t.Fatal(err)
	}
	cfg, err = store.Read()
	if err != nil {
		t.Fatal(err)
	}
	v := openWorkspace(s, "rt")
	e := &events.Entry{Kind: events.Notice, IsError: true, Text: "You've hit your session limit · resets 3pm"}
	kind := "claude-code-native"
	if provider == cliusage.Codex {
		kind = "codex-native"
	}
	tk := &taskView{session: &events.Session{Entries: []*events.Entry{e}}}
	tk.meta.Runtime, tk.meta.ID = kind, "chat-quota"
	s.mu.Lock()
	v.tasks[tk.meta.ID] = tk
	u := &s.cli
	u.cfg = cfg
	u.refreshing = false
	u.saving = false
	u.nextQuery = time.Now().Add(time.Hour)
	r := &quotaRetry{account: cfg.Accounts[0], view: v, notice: e}
	u.recoveries = map[*taskView]*quotaRetry{tk: r}
	s.mu.Unlock()
	return s, v, tk, r, e
}

func TestQuotaFailureKeepsRecoveryAndRetries(t *testing.T) {
	s, _, _, r, _ := quotaRecoveryFixture(t, cliusage.Codex)
	now := time.Now()
	u := &s.cli
	s.mu.Lock()
	s.notice = ""
	u.readings = map[string]cliusage.Reading{r.account.ID: {At: now, Problem: "HTTP 429"}}
	s.resolveQuota()
	if len(u.recoveries) != 1 || !r.warned || r.timer != nil || !strings.Contains(s.notice, "稍后重试") {
		s.mu.Unlock()
		t.Fatal("failed quota dropped the recovery", len(u.recoveries), r.warned, r.timer != nil, s.notice)
	}
	if u.quotaWake == nil {
		s.mu.Unlock()
		t.Fatal("no retry timer scheduled")
	}
	u.quotaWake.Stop()
	// A successful but lagging 99% reading with a future reset still keeps
	// the recovery and schedules a continue at that reset.
	u.readings[r.account.ID] = cliusage.Reading{At: now, Windows: []cliusage.Window{{Used: 99, Reset: now.Add(time.Hour)}}}
	s.resolveQuota()
	if len(u.recoveries) != 1 || r.timer == nil || r.when.IsZero() || !strings.Contains(s.notice, "重置后继续") {
		s.mu.Unlock()
		t.Fatal("lagging reading dropped the recovery", len(u.recoveries), r.timer != nil, r.when, s.notice)
	}
	r.timer.Stop()
	if u.quotaWake != nil {
		u.quotaWake.Stop()
	}
	s.mu.Unlock()
}

func TestQuotaTimerWorksWhileRemote(t *testing.T) {
	oldGrace := quotaResetGrace
	quotaResetGrace = 10 * time.Millisecond
	defer func() { quotaResetGrace = oldGrace }()
	s, _, tk, r, _ := quotaRecoveryFixture(t, cliusage.Codex)
	now := time.Now()
	u := &s.cli
	s.mu.Lock()
	s.startErr = "testing"
	u.readings = map[string]cliusage.Reading{r.account.ID: {At: now, Windows: []cliusage.Window{{Used: 100, Reset: now.Add(80 * time.Millisecond)}}}}
	local := &localSnapshot{
		views: s.views, workspaces: s.workspaces, byRuntime: s.byRuntime, index: s.index,
	}
	s.remote.local = local
	s.remote.activeID = "remote-device"
	s.views = map[string]*wsView{}
	s.workspaces = nil
	s.byRuntime = map[string]string{}
	s.index = map[string][]tasks.Task{}
	s.withLocalState(s.resolveQuota)
	if r.timer == nil {
		s.mu.Unlock()
		t.Fatal("reset timer not scheduled")
	}
	s.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		gotErr := tk.err
		remaining := len(u.recoveries)
		remoteViews := len(s.views)
		s.mu.Unlock()
		if gotErr != "" {
			if remaining != 0 || remoteViews != 0 {
				t.Fatal("remote state or recovery not updated", remaining, remoteViews)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reset timer did not resume the waiting task while remote")
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	r.timer.Stop()
	if u.quotaWake != nil {
		u.quotaWake.Stop()
	}
	s.mu.Unlock()
}

func TestSystemQuotaInSummaryAndAccountPage(t *testing.T) {
	s, tt := quotaTestShell(t)
	now := time.Now()
	sys := cliusage.SystemAccount(cliusage.Claude)
	s.mu.Lock()
	s.cli.cfg = cliusage.Config{Active: map[string]string{}, Hidden: map[string]bool{}}
	s.cli.nextQuery = now.Add(time.Hour)
	s.cli.readings = map[string]cliusage.Reading{
		sys.ID: {At: now, Windows: []cliusage.Window{{Label: "5 小时", Used: 42, Reset: now.Add(time.Hour)}}},
	}
	label, tip := s.quotaSummary()
	s.mu.Unlock()
	if !strings.Contains(label, "Claude 42%") || !strings.Contains(tip, "跟随本机") || !strings.Contains(tip, "已用 42.0%") {
		t.Fatal(label, tip)
	}
	tt.Frame()
	if err := tt.Click("账号与额度"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"跟随本机", "已用 42.0%", "登录 Claude 账号", "导入本机登录"} {
		if !tt.HasText(want) {
			t.Fatal("missing account page text", want, tt.Texts())
		}
	}
}

// The stopped task remembers the account as it was. Renaming it or renewing
// its token in the meantime must not drop the one automatic continuation.
func TestAutoSwitchContinuesAfterAccountMetadataChange(t *testing.T) {
	s, _, tk, _, _ := quotaRecoveryFixture(t, cliusage.Codex)
	store := s.App.CLI
	cfg, _ := store.Read()
	old := cfg.Accounts[0]
	if err := store.Add(cliusage.Codex, "spare", "acct-2", "synthetic-2"); err != nil {
		t.Fatal(err)
	}
	if err := store.Rename(old, "renamed"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = store.Read()
	cfg.AutoSwitch, cfg.Resume = true, false
	if err := store.Preferences(cfg); err != nil {
		t.Fatal(err)
	}
	spare := cfg.Accounts[1]
	now := time.Now()
	s.mu.Lock()
	u := &s.cli
	u.cfg = cfg
	u.readings = map[string]cliusage.Reading{
		old.ID:   {At: now, Windows: []cliusage.Window{{Used: 100, Reset: now.Add(time.Hour)}}},
		spare.ID: {At: now, Windows: []cliusage.Window{{Used: 1, Reset: now.Add(time.Hour)}}},
	}
	s.resolveQuota()
	s.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.mu.Lock()
		done, continued := !u.saving && len(u.recoveries) == 0, tk.quotaContinued
		active := u.cfg.Active[cliusage.Codex]
		s.mu.Unlock()
		if done {
			if active != spare.ID || !continued {
				t.Fatal("task was not continued on the other account", active, continued)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("switch did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
