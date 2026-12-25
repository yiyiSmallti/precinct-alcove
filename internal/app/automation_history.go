package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

func automationRun(c board.Card) AutoRun {
	r := AutoRun{CardID: c.ID, At: c.CreatedAt, State: c.State, OK: c.State == board.Done, Remark: runRemark(c)}
	if c.Deliverable != nil && r.Remark == "" {
		r.Remark = c.Deliverable.Summary
	}
	for _, run := range c.Runs {
		r.Tokens += run.Tokens
		if !run.Started.IsZero() && run.Ended.After(run.Started) {
			r.Duration += run.Ended.Sub(run.Started)
		}
		if strings.HasPrefix(run.Result, "skipped_") {
			r.State = run.Result
		}
		if run.Reason == "执行者" {
			r.Session = "task-auto-" + c.ID
		}
	}
	return r
}

// The cursor is an immutable card id, so a newly accepted run does not
// duplicate the last row of a previous page.
func (a *App) AutomationHistory(bot, id, cursor string, limit int) ([]AutoRun, string) {
	tr, ok := a.findRuleTrigger(bot, id)
	if !ok {
		return nil, ""
	}
	list := a.scheduleRuns()[bot]
	var out []AutoRun
	limit = min(100, max(1, limit))
	for i := len(list) - 1; i >= 0; i-- {
		c := list[i]
		if !cardOfTrigger(c, id, tr.Card) {
			continue
		}
		if cursor != "" {
			if cursor == c.ID {
				cursor = ""
			}
			continue
		}
		if len(out) == limit {
			return out, out[len(out)-1].CardID
		}
		out = append(out, automationRun(c))
	}
	return out, ""
}

func (a *App) AutomationAction(ctx context.Context, bot, id, cardID string, rerun bool) error {
	if rerun {
		a.bots.auto.edit.Lock()
		defer a.bots.auto.edit.Unlock()
		defer a.useBot(bot)()
	}
	tr, ok := a.findRuleTrigger(bot, id)
	c, err := a.Board.Get(cardID)
	if !ok || err != nil || c.Assignee != bot || !cardOfTrigger(c, id, tr.Card) {
		return board.ErrNotFound
	}
	if !rerun {
		_, err = a.CardAction(ctx, mesh.CardUpdateRequest{ID: cardID, Action: "cancel"})
		return err
	}
	if !foundBot(a.AutomationContacts(), bot) {
		return ErrNoSuchAutomation
	}
	if !board.Terminal(c.State) {
		return errors.New("运行尚未结束")
	}
	// The same work in the same place: the automation may have been given
	// other work, another folder or another destination since.
	r, err := a.autoRunRule(c)
	if err != nil {
		return err
	}
	next := scheduleCard(bot, r.Trigger, "")
	next.Automation, next.Title, next.Body, next.WorkspaceID = id, c.Title, c.Body, c.WorkspaceID
	_, err = a.startAutomation(ctx, r, next, false)
	return err
}

// Save the destination with the accepted run. Later edits must not redirect
// an in-flight result to a different endpoint.
type autoDelivery struct {
	Bot, Results, URLKey string
	Local                bool
	// Direct is a local executor run, queued and admitted by the scheduler.
	Direct bool `json:"direct,omitempty"`
}

func (a *App) pendingLocked() error {
	st := &a.bots.auto
	if st.pending != nil {
		return nil
	}
	p := map[string]autoDelivery{}
	if err := fsutil.ReadJSON(a.autoPath("runs", "pending"), &p); err != nil {
		return err
	}
	if p == nil {
		return errors.New("运行记录损坏")
	}
	st.pending = p
	st.sending = map[string]bool{}
	return nil
}

func (a *App) trackDeliveryLocked(id string, d autoDelivery) error {
	if err := a.pendingLocked(); err != nil {
		return err
	}
	st := &a.bots.auto
	st.pending[id] = d
	if err := fsutil.WriteJSON(a.autoPath("runs", "pending"), st.pending, 0600); err != nil {
		delete(st.pending, id)
		return err
	}
	return nil
}

func (a *App) forgetAutoTrial(key string) {
	if strings.HasPrefix(key, "automation-trial-") {
		_ = a.Creds.Secrets.Delete(key)
	}
}
func (a *App) untrackDelivery(id string) {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.pending, id)
	delete(st.sending, id)
	_ = fsutil.WriteJSON(a.autoPath("runs", "pending"), st.pending, 0600)
}
func (a *App) pumpAutoResults(ctx context.Context) {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	if a.pendingLocked() != nil || st.closed {
		return
	}
	for id, d := range st.pending {
		if st.sending[id] || st.cancel[id] != nil {
			continue
		}
		c, err := a.Board.Get(id)
		if err != nil {
			continue
		}
		if d.Direct && !board.Terminal(c.State) {
			if db := a.savedScheduler(); db != nil {
				if t, ok := db.Get(cardJob(c)); ok && (t.State == sched.Queued || t.State == sched.Running) {
					continue // the scheduler owns this run; restart reconciles it
				}
			}
		}
		interrupted := d.Local && !board.Terminal(c.State) && slices.ContainsFunc(c.Runs, func(run board.Run) bool { return run.Reason == "执行者" || run.Reason == "自动化准备" })
		if !interrupted && !board.Terminal(c.State) {
			continue
		}
		st.sending[id] = true
		go func() {
			if interrupted {
				a.finishAutomation(c, board.Failed, "客户端退出，运行中断", 0, board.Failed)
				c, _ = a.Board.Get(id)
			}
			if c.Assignee == d.Bot && c.State != board.Cancelled {
				if err := a.sendAutoResult(ctx, d, c); err != nil {
					_, _ = a.Board.Update(id, func(x *board.Card) error {
						x.Note = strings.TrimSpace(x.Note + "\n结果投递失败：" + err.Error())
						return nil
					})
					a.boardChanged()
				}
			}
			a.forgetAutoTrial(d.URLKey)
			a.untrackDelivery(id)
			if d.URLKey != "" {
				a.sweepAutomations() // the address may have been replaced meanwhile
			}
		}()
	}
}

var autoHTTP = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// indexInbox is the plugin whose conversation is Index's while her assistant
// plugin is installed: her name opens that page, and her bot conversation is
// shown nowhere.
func (a *App) indexInbox(bot string) string {
	if bot != bots.IndexID || a.cfg.Inbox == nil {
		return ""
	}
	list, err := a.Plugins.List()
	if err != nil {
		return ""
	}
	return host.Assistant(list)
}

func (a *App) sendAutoResult(ctx context.Context, d autoDelivery, c board.Card) error {
	run := automationRun(c)
	body := run.Remark
	if body == "" {
		body = "已完成"
	}
	switch d.Results {
	case "notify":
		if a.cfg.Notify == nil || a.cfg.CanNotify != nil && !a.cfg.CanNotify() {
			return errors.New("本机通知不可用")
		}
		a.cfg.Notify(c.Title, body)
	case "webhook":
		raw, err := a.Creds.Secrets.Get(d.URLKey)
		if err != nil {
			return errors.New("无法读取地址")
		}
		data, _ := json.Marshal(map[string]any{"automationId": c.Automation, "title": c.Title, "run": run})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(raw), bytes.NewReader(data))
		if err != nil {
			return errors.New("结果地址无效")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", c.ID)
		resp, err := autoHTTP.Do(req)
		if err != nil {
			return errors.New("无法连接 Webhook")
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("Webhook 返回 %d", resp.StatusCode)
		}
	case "chat":
		if plugin := a.indexInbox(c.Assignee); plugin != "" {
			item, _ := json.Marshal(map[string]string{"id": "automation-" + c.ID, "kind": "message", "text": c.Title + "\n\n" + body, "ts": a.now().Format(time.RFC3339)})
			return a.cfg.Inbox(plugin, item)
		}
		m := bots.Message{ID: "automation-" + c.ID, Kind: "text", From: "bot", Text: c.Title + "\n" + body, TS: a.now()}
		fresh, err := a.upsertMessage(a.Identity.ID, c.Assignee, m)
		if err != nil {
			return err
		}
		if fresh {
			a.broadcastBotMessage(c.Assignee, m)
			a.botsChanged()
		}
	}
	return nil
}
