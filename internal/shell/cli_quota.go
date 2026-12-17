package shell

import (
	"context"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type quotaRetry struct {
	view    *wsView
	account cliusage.Account
	notice  *events.Entry
	timer   *time.Timer
}

func (s *Shell) cancelQuotaRetry(t *taskView) {
	if r := s.cli.recoveries[t]; r != nil && r.timer != nil {
		r.timer.Stop()
	}
	delete(s.cli.recoveries, t)
}

// A refresh uses only saved accounts. Neither CLI auth files nor messages
// in the transcript are used for authentication or as network parameters.
func (s *Shell) checkQuota() {
	u := &s.cli
	if s.quitting.Load() || u.refreshing || u.saving || len(u.cfg.Accounts) == 0 || time.Now().Before(u.nextQuery) {
		return
	}
	u.refreshing = true
	accounts := u.cfg.Accounts
	u.nextQuery = time.Now().Add(5 * time.Minute)
	go func() {
		readings := map[string]cliusage.Reading{}
		for _, a := range accounts {
			if s.quitting.Load() {
				return
			}
			readings[a.ID] = s.App.CLI.Quota(context.Background(), a)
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
			for _, a := range accounts {
				if (a.Provider == cliusage.Claude || a.Provider == cliusage.Codex) && u.cfg.Active[a.Provider] != a.ID {
					continue
				}
				full, _ := readings[a.ID].Exhausted(time.Now())
				old, _ := previous[a.ID].Exhausted(time.Now())
				if full && !old {
					s.notice = a.Provider + " · " + a.Label + " 额度已用完。" + quotaText(readings[a.ID])
				}
			}
			s.withLocalState(s.resolveQuota)
			next := u.nextQuery
			time.AfterFunc(time.Until(next), func() {
				s.post(func() {
					if u.nextQuery.Equal(next) {
						s.checkQuota()
					}
				})
			})
		})
	}()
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
	s.notice = provider + " 达到用量限制，可在「设置 › 用量 › 账号与额度」查看。"
	u := &s.cli
	a, ok := u.cfg.Find(provider, u.cfg.Active[provider])
	if !ok || s.App == nil || s.App.Runtimes == nil {
		return
	}
	proc := s.App.Runtimes.ByID(t.runtimeID)
	if proc == nil || proc.Spec.Owner != "" || proc.Spec.RouteGeneration != "cli/"+a.ID {
		return
	}
	if (u.cfg.AutoSwitch || u.cfg.Resume) && !t.quotaContinued {
		if u.recoveries == nil {
			u.recoveries = map[*taskView]*quotaRetry{}
		}
		u.recoveries[t] = &quotaRetry{view: v, account: a, notice: e}
	}
	u.nextQuery = time.Time{}
	s.checkQuota()
}

func (s *Shell) validQuotaRetry(t *taskView, r *quotaRetry) bool {
	return s.cli.recoveries[t] == r && !s.isRemote() && !s.readOnly(t) && !t.starting && !t.session.Running() && t.run == nil &&
		r.view.ws.OwnerName() == workspace.Personal && cliusage.Provider(t.meta.RuntimeKind()) == r.account.Provider &&
		endedShort(t.session) == r.notice && !s.workBlocked(r.view, t)
}

func (s *Shell) resolveQuota() {
	u := &s.cli
	if u.saving || s.quitting.Load() {
		return
	}
	// Switch proactively as well as after an interrupted turn. Busy
	// processes retain their login until the next idle launch.
	for _, a := range u.cfg.Accounts {
		reading := u.readings[a.ID]
		if full, _ := reading.Exhausted(time.Now()); !full || reading.At.Before(time.Now().Add(-5*time.Minute)) {
			continue
		}
		if to := u.cfg.Alternative(a, u.readings, time.Now()); to != "" {
			u.saving = true
			go func() {
				err := s.App.CLI.Switch(a.Provider, a.ID, to, true)
				s.post(func() {
					u.saving = false
					if err != nil {
						s.notice = "自动换号失败：" + describe(err)
						for task, pending := range u.recoveries {
							if pending.account == a {
								s.cancelQuotaRetry(task)
							}
						}
						return
					}
					u.cfg.Active[a.Provider] = to
					next, _ := u.cfg.Find(a.Provider, to)
					s.notice = a.Provider + " 额度已用完，已切换到 " + next.Label
					s.withLocalState(func() {
						for task, pending := range u.recoveries {
							if pending.account == a {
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
	for t, r := range u.recoveries {
		a := r.account
		if !s.validQuotaRetry(t, r) || u.cfg.Active[a.Provider] != a.ID || !u.cfg.Resume && r.timer != nil {
			s.cancelQuotaRetry(t)
			continue
		}
		if r.timer != nil {
			continue
		}
		full, reset := u.readings[a.ID].Exhausted(time.Now())
		if !full {
			s.cancelQuotaRetry(t)
			continue
		}
		if !u.cfg.Resume || reset.IsZero() {
			s.cancelQuotaRetry(t)
			continue
		}
		s.notice = a.Provider + " 额度已用完，将在 " + reset.Local().Format("01-02 15:04") + " 重置后继续，可在账号与额度中取消。"
		r.timer = time.AfterFunc(time.Until(reset.Add(5*time.Second)), func() {
			s.post(func() {
				if u.recoveries[t] != r {
					return
				}
				if !u.cfg.Resume || u.saving || u.cfg.Active[a.Provider] != a.ID {
					s.cancelQuotaRetry(t)
					return
				}
				s.continueQuota(t, r)
			})
		})
	}
}

func (s *Shell) continueQuota(t *taskView, r *quotaRetry) {
	valid := s.validQuotaRetry(t, r)
	s.cancelQuotaRetry(t)
	if valid {
		s.sendLocalWithMode(r.view, t, "请从上次因额度中断的位置继续，先核对已有进展，避免重复执行已完成的操作。", quotaContinueMode, false, nil)
	}
}

const quotaContinueMode = "cli-quota-resume"
