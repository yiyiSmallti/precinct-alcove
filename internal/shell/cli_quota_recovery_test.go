package shell

import (
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
)

// One reset, one continuation: what turn recovery keeps is not watched for
// its reset here too, and its setting speaks for both.
func TestQuotaLeavesTheResetToTurnRecovery(t *testing.T) {
	s, v, tk, r, _ := quotaRecoveryFixture(t, cliusage.Codex)
	s.mu.Lock()
	defer s.mu.Unlock()
	u := &s.cli
	now := time.Now()
	s.recovery.store = &app.RecoveryStore{}
	if !s.quotaResumes(tk) {
		t.Fatal("an error without a time is nobody's")
	}
	w := &turnWatch{record: turnRecord(v, tk), phase: pendingResume}
	w.record.Reset = now.Add(time.Hour)
	s.recovery.turns = map[*taskView]*turnWatch{tk: w}
	u.readings = map[string]cliusage.Reading{r.account.ID: {At: now, Windows: []cliusage.Window{{Used: 100, Reset: now.Add(time.Hour)}}}}
	s.resolveQuota()
	if len(u.recoveries) != 0 || r.timer != nil {
		t.Fatal("the same reset is watched twice")
	}
	delete(s.recovery.turns, tk)
	s.recovery.store.ManualLimit = true
	if s.quotaResumes(tk) {
		t.Fatal("goes on by itself with the setting off")
	}
}

// After a switch of accounts a turn with a step in doubt asks first.
func TestQuotaSwitchAsksAboutAStepInDoubt(t *testing.T) {
	s, v, tk := supervisedShell(t, "hang")
	e := startedTurn(s, v, tk)
	e.tool(s, "1", "bash", `{"command":"make deploy"}`, "", false)
	limitEnd(e, s, "usage limit, try again in 2 hours")
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.recovery.turns[tk]
	if w == nil || !w.record.Confirm {
		t.Fatalf("test setup: %+v", w)
	}
	kind := tk.meta.Runtime
	tk.meta.Runtime = "codex-native"
	r := &quotaRetry{view: v, account: cliusage.Account{Provider: cliusage.Codex, ID: "a"}, notice: endedShort(tk.session)}
	s.cli.recoveries = map[*taskView]*quotaRetry{tk: r}
	if !s.validQuotaRetry(tk, r) {
		t.Fatal("test setup: not valid")
	}
	s.continueQuota(tk, r)
	tk.meta.Runtime = kind
	if tk.session.Running() || tk.starting || s.recovery.turns[tk] != w || w.phase != awaitingConsent || !w.record.Reset.IsZero() {
		t.Fatalf("went on without the user: %+v", w)
	}
}
