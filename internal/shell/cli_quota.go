package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

const (
	quotaPoll      = 5 * time.Minute
	quotaRetryWait = time.Minute
	quotaReadAge   = 5 * time.Minute
)

var quotaResetGrace = 5 * time.Second

type quotaRetry struct {
	view    *wsView
	account cliusage.Account
	notice  *events.Entry
	timer   *time.Timer
	when    time.Time
	warned  bool
}

// quotaResumes reports whether t's account is watched for the reset here.
// Turn recovery (turn_recovery.go) keeps, across restarts too, a turn whose
// error named the reset, and continues it once; a second watch would continue
// it twice. What is left is an error without a time, under the same setting.
func (s *Shell) quotaResumes(t *taskView) bool {
	if s.recovery.store == nil {
		return s.cli.cfg.Resume
	}
	if w := s.recovery.turns[t]; w != nil && !w.record.Reset.IsZero() {
		return false
	}
	return !s.recovery.store.ManualLimit
}

// quotaUnsettled reports whether the turn that just ended left a step whose
// outcome nobody knows. Turn recovery asks the user about the ones it keeps.
func (s *Shell) quotaUnsettled(v *wsView, t *taskView) bool {
	if s.recovery.store == nil || s.recovery.turns[t] != nil {
		return false
	}
	from := 0
	for i, e := range t.session.Entries {
		if e.Kind == events.User {
			from = i
		}
	}
	return s.unsettled(v, t, &turnWatch{from: from})
}

func (s *Shell) cancelQuotaRetry(t *taskView) {
	if r := s.cli.recoveries[t]; r != nil && r.timer != nil {
		r.timer.Stop()
	}
	delete(s.cli.recoveries, t)
}

// A refresh uses saved accounts and the installed CLIs' machine logins for
// quota display. Neither changes CLI auth files; only saved accounts can be
// selected as executors. Reading machine logins happens off the UI path
// because on macOS it may query the keychain.
func (s *Shell) checkQuota() {
	u := &s.cli
	if s.quitting.Load() || s.App == nil || s.App.CLI == nil || u.refreshing || u.saving || time.Now().Before(u.nextQuery) {
		return
	}
	u.refreshing = true
	u.nextQuery = time.Now().Add(quotaPoll)
	base := append([]cliusage.Account(nil), u.cfg.Accounts...)
	go func() {
		accounts := base
		for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
			if auth, err := cliusage.ReadLocalAuth(provider); err == nil && auth.AccessToken != "" {
				accounts = append(accounts, cliusage.SystemAccount(provider))
			}
		}
		readings := map[string]cliusage.Reading{}
		if len(accounts) > 0 && s.App != nil && s.App.CLI != nil {
			for _, a := range accounts {
				if s.quitting.Load() {
					return
				}
				readings[a.ID] = s.App.CLI.Quota(context.Background(), a)
			}
		}
		s.post(func() {
			u.refreshing = false
			if s.quitting.Load() {
				return
			}
			if u.nextQuery.IsZero() {
				s.checkQuota()
				return
			}
			previous := u.readings
			u.readings = readings
			now := time.Now()
			for _, a := range accounts {
				if (a.Provider == cliusage.Claude || a.Provider == cliusage.Codex) && !u.cfg.IsActive(a) {
					continue
				}
				if readings[a.ID].Problem != "" || readingStale(readings[a.ID], now) {
					continue
				}
				full, _ := readings[a.ID].Exhausted(now)
				old, _ := previous[a.ID].Exhausted(now)
				// A limit already reached when quota is first read shows in
				// the status bar and account page; only a new exhaustion
				// raises the window's notice.
				_, seen := previous[a.ID]
				if full && !old && seen {
					s.notice = fmt.Sprintf(tx("%s · %s 额度已用完。%s"), a.Provider, a.Label, s.quotaText(readings[a.ID]))
				}
			}
			s.withLocalState(s.resolveQuota)
			next := u.nextQuery
			if next.IsZero() {
				next = now
			}
			time.AfterFunc(time.Until(next), func() {
				s.post(func() {
					if u.nextQuery.Equal(next) && !s.quitting.Load() {
						s.checkQuota()
					}
				})
			})
		})
	}()
}

func readingStale(r cliusage.Reading, now time.Time) bool {
	return r.At.IsZero() || now.Sub(r.At) > quotaReadAge
}

// Only an error notice ending a local turn is eligible. A tool's output
// and assistant text cannot schedule a follow-up or choose an account.
func (s *Shell) quotaStopped(v *wsView, t *taskView) {
	provider := cliusage.Provider(t.meta.RuntimeKind())
	if provider == "" || v.ws.OwnerName() != workspace.Personal || t.isTerminal() || t.meta.Source != "" || t.stopping {
		return
	}
	e := endedShort(t.session)
	if e == nil || !e.IsError || !cliusage.LimitError(e.Text) {
		return
	}
	s.notice = fmt.Sprintf(tx("%s 达到用量限制，可在「设置 › 用量 › 账号与额度」查看。"), provider)
	u := &s.cli
	activeID := u.cfg.Active[provider]
	var a cliusage.Account
	var ok bool
	if activeID == "" {
		a = cliusage.SystemAccount(provider)
		ok = true
	} else {
		a, ok = u.cfg.Find(provider, activeID)
	}
	if !ok || s.App == nil || s.App.Runtimes == nil {
		return
	}
	expected := "cli/" + a.ID
	if a.IsSystem() {
		// Follow-machine keeps the user's own CLI login and launch env.
		expected = ""
	}
	proc := s.App.Runtimes.ByID(t.runtimeID)
	if proc == nil || proc.Spec.Owner != "" || !cliRouteMatches(proc.Spec.RouteGeneration, expected) {
		return
	}
	if (u.cfg.AutoSwitch || s.quotaResumes(t)) && !t.quotaContinued && !s.quotaUnsettled(v, t) {
		if u.recoveries == nil {
			u.recoveries = map[*taskView]*quotaRetry{}
		}
		u.recoveries[t] = &quotaRetry{view: v, account: a, notice: e}
	}
	u.nextQuery = time.Time{}
	s.checkQuota()
}

// Account launches append a token fingerprint to cli/<account id>, so a
// refreshed token gets a fresh runtime. Matching the prefix keeps a running
// turn's quota stop attached to its account.
func cliRouteMatches(generation, base string) bool {
	if base == "" {
		return generation == ""
	}
	return generation == base || strings.HasPrefix(generation, base+"/")
}

func (s *Shell) validQuotaRetry(t *taskView, r *quotaRetry) bool {
	return s.cli.recoveries[t] == r && !s.readOnly(t) && !t.starting && !t.session.Running() && t.run == nil &&
		r.view.ws.OwnerName() == workspace.Personal && cliusage.Provider(t.meta.RuntimeKind()) == r.account.Provider &&
		endedShort(t.session) == r.notice && !s.workBlocked(r.view, t)
}

func (s *Shell) quotaCandidates() []cliusage.Account {
	u := &s.cli
	accounts := append([]cliusage.Account(nil), u.cfg.Accounts...)
	for _, provider := range []string{cliusage.Claude, cliusage.Codex} {
		if u.cfg.Active[provider] != "" {
			continue
		}
		sys := cliusage.SystemAccount(provider)
		if _, ok := u.readings[sys.ID]; ok {
			accounts = append(accounts, sys)
		}
	}
	return accounts
}

func (s *Shell) wakeQuota(at time.Time) {
	u := &s.cli
	if u.quotaWake != nil {
		u.quotaWake.Stop()
	}
	u.quotaWake = time.AfterFunc(time.Until(at), func() {
		s.post(func() {
			u.quotaWake = nil
			if s.quitting.Load() {
				return
			}
			u.nextQuery = time.Time{}
			s.checkQuota()
		})
	})
}

func (s *Shell) resolveQuota() {
	u := &s.cli
	if u.saving || s.quitting.Load() {
		return
	}
	now := time.Now()
	// Switch proactively as well as after an interrupted turn. Busy
	// processes retain their login until the next idle launch.
	for _, a := range s.quotaCandidates() {
		reading, ok := u.readings[a.ID]
		if !ok || reading.Problem != "" || readingStale(reading, now) {
			continue
		}
		if full, _ := reading.Exhausted(now); !full {
			continue
		}
		if to := u.cfg.Alternative(a, u.readings, now); to != "" {
			u.saving = true
			provider, from := a.Provider, u.cfg.Active[a.Provider]
			go func() {
				err := s.App.CLI.Switch(provider, from, to, true)
				s.post(func() {
					u.saving = false
					if err != nil {
						s.notice = tx("自动换号失败：") + describe(err)
						retry := false
						for task, pending := range u.recoveries {
							if pending.account.ID != a.ID {
								continue
							}
							if s.quotaResumes(task) {
								retry = true
							} else {
								s.cancelQuotaRetry(task)
							}
						}
						if retry || len(u.recoveries) == 0 && u.cfg.Resume {
							s.wakeQuota(time.Now().Add(quotaRetryWait))
						}
						return
					}
					u.cfg.Active[provider] = to
					next, _ := u.cfg.Find(provider, to)
					s.notice = fmt.Sprintf(tx("%s 额度已用完，已切换到 %s"), a.Provider, next.Label)
					s.withLocalState(func() {
						for task, pending := range u.recoveries {
							if pending.account.ID == a.ID {
								s.continueQuota(task, pending)
							}
						}
						s.resolveQuota()
					})
				})
			}()
			return
		}
	}
	needRetry := false
	for t, r := range u.recoveries {
		a, resumes := r.account, s.quotaResumes(t)
		if !s.validQuotaRetry(t, r) || !u.cfg.IsActive(a) {
			s.cancelQuotaRetry(t)
			continue
		}
		if !u.cfg.AutoSwitch && !resumes {
			s.cancelQuotaRetry(t)
			continue
		}
		if !resumes && r.timer != nil {
			s.cancelQuotaRetry(t)
			continue
		}
		reading, ok := u.readings[a.ID]
		if !ok || reading.Problem != "" || readingStale(reading, now) {
			// A failed, rate-limited, unauthorized or stale quota response
			// keeps the waiting task; it is never silently dropped.
			if !r.warned {
				r.warned = true
				s.notice = fmt.Sprintf(tx("%s 额度查询暂时失败，任务续跑会稍后重试；可在账号与额度中取消。"), a.Provider)
			}
			needRetry = true
			continue
		}
		full, reset := reading.Exhausted(now)
		if !full {
			// The service may still show 99%, or the window may already
			// have reset. Use the earliest future reset to wait, not drop.
			reset = reading.NextReset(now)
			if reset.IsZero() {
				if resumes {
					s.continueQuota(t, r)
					continue
				}
				// Auto-switch only: no account is exhausted now and none
				// was usable above, so wait for the next quota check.
				needRetry = true
				continue
			}
		}
		if !resumes {
			// Auto-switch only waits for a usable alternative, never
			// continues on the exhausted account at reset by itself.
			if !r.warned {
				r.warned = true
				s.notice = fmt.Sprintf(tx("%s 暂无可切换账号，稍后重试；可在账号与额度中取消。"), a.Provider)
			}
			needRetry = true
			continue
		}
		if full && reset.IsZero() {
			if !r.warned {
				r.warned = true
				s.notice = fmt.Sprintf(tx("%s 额度已用完，正在等待服务返回重置时间；可在账号与额度中取消。"), a.Provider)
			}
			needRetry = true
			continue
		}
		when := reset.Add(quotaResetGrace)
		if r.timer != nil {
			if r.when.Equal(when) {
				continue
			}
			r.timer.Stop()
		}
		r.warned = false
		r.when = when
		s.notice = fmt.Sprintf(tx("%s 额度已用完，将在 %s 重置后继续，可在账号与额度中取消。"), a.Provider, reset.Local().Format("01-02 15:04"))
		r.timer = time.AfterFunc(time.Until(when), func() {
			s.post(func() {
				s.withLocalState(func() {
					if u.recoveries[t] != r {
						return
					}
					if !s.quotaResumes(t) || u.saving || !u.cfg.IsActive(a) {
						s.cancelQuotaRetry(t)
						return
					}
					s.continueQuota(t, r)
				})
			})
		})
	}
	if needRetry {
		// The ordinary poll timer may be five minutes away; retry sooner
		// without discarding the waiting tasks.
		s.wakeQuota(now.Add(quotaRetryWait))
	}
}

func (s *Shell) continueQuota(t *taskView, r *quotaRetry) {
	valid := s.validQuotaRetry(t, r)
	s.cancelQuotaRetry(t)
	if w := s.recovery.turns[t]; valid && w != nil && w.record.Confirm && !w.record.Approved {
		// Another account can go on now, but a step may be half done: the
		// user has the word, without waiting for the old account's reset.
		w.detach()
		w.record.Reset, w.due = time.Time{}, time.Time{}
		w.phase, w.note = awaitingConsent, "已切换到可用账号，请核对后继续"
		s.persistTurn(w.record, true)
		if t.meta.ID != r.view.current || s.page != pageWS+r.view.ws.ID {
			t.meta.Unread = true
		}
		go s.App.RecoveryAlert(t.meta.ID, "已切换到可用账号，有任务等你确认继续")
		return
	}
	if valid {
		s.sendLocalWithMode(r.view, t, tx("请从上次因额度中断的位置继续，先核对已有进展，避免重复执行已完成的操作。"), quotaContinueMode, false, nil)
	}
}

const quotaContinueMode = "cli-quota-resume"
