package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// Orchestration cards are a one-way mirror of the scheduler's records:
// records remain the only state machine; the board never writes back.
//
// Mapping (scheduler -> card):
//
//	orchRun                 parent card, ID = run ID, ParentID empty,
//	                        Title = clipped objective, Body = objective,
//	                        State = running/open, done when all tasks are
//	                        completed, cancelled when closed unfinished.
//	orchTask                child card, ID = task ID, ParentID = task.Parent
//	                        or run ID, Needs = the task's task dependencies
//	                        (v.taskDeps), Body = spec, Worktree = its tree.
//	statusPending/Ready     card.State = queued (reason in Note)
//	statusBlocked/gate      card.State = waiting, Question = open gate
//	statusDispatched        running, or queued while its dispatch waits
//	                        (dependencies, gate, worker limit reason in Note)
//	statusCompleted/Failed/ cancelled -> card.State done/failed/cancelled
//	statusCancelled
//	each worker dispatch     one board.Run on its task card: started/ended,
//	                        device, executor outcome/reason, tokens, result
//	orchGate open            task card Question (options answered by text)
//	orchGate answered        task card Answers entry
//	ask mail (decision_gate) unanswered from last dispatch -> card Question;
//	                        replies -> card Answers
//	task note                task card Note (with the old row's detail)
//	dependencies             card.Needs; gates also stay scheduler edges
//	concurrency/retry/broken enforced by the scheduler and its dispatch/status
//	                        views; they change card State/Note/Runs, never
//	                        add a second state machine here.
//	orchShown                open run with tasks all completed/cancelled is
//	                        kept until orchShown after its last update; a
//	                        closed run likewise, then its cards are removed.
//	old runs (no marker)     never get cards; they keep the old panel rows
//	                        until they end (upgrade compatibility).
//
// Card actions are forwarded as existing commands: answer -> gate-resolve
// or reply, cancel on a run -> run-close, cancel/stop on a task ->
// worker-stop (or cancelling a waiting task), retry -> worker-start retry.
// The scheduler's card dispatcher skips these cards: they are never handed
// to a bot or checker.

// orchCardOrigin marks the persisted board cards kept by orchestration.
const orchCardOrigin = "编排"

// isOrchestrationCard reports whether c is the board mirror of orchestration.
func isOrchestrationCard(c board.Card) bool { return c.Origin == orchCardOrigin }

// IsOrchestrationCard reports whether c is the board mirror of orchestration,
// for the window's filters and read-only rules.
func IsOrchestrationCard(c board.Card) bool { return isOrchestrationCard(c) }

// syncOrchestrationCards writes the scheduler's orchestration view into the
// board as real cards. It is idempotent: card IDs are the record IDs, so a
// repeated refresh or restart updates the same card and never adds another.
func (a *App) syncOrchestrationCards(v *orchView, rows []PanelTask) {
	if a.Board == nil {
		return
	}
	a.orch.cards.Lock()
	defer a.orch.cards.Unlock()

	rowByID := make(map[string]PanelTask, len(rows))
	for _, r := range rows {
		rowByID[r.ID] = r
	}
	now := a.now()
	var mail []Mail
	mailRead := false
	readMail := func() []Mail {
		if !mailRead {
			mail = a.mailbox().List()
			mailRead = true
		}
		return mail
	}

	desired := map[string]board.Card{}
	for _, r := range v.runs {
		if !v.carded[r.ID] {
			continue // a run from before cards keeps its old rows
		}
		var kids []*orchTaskState
		for _, s := range v.tasks {
			if s.Run == r.ID {
				kids = append(kids, s)
			}
		}
		lastAt := r.t.Updated
		if lastAt.IsZero() {
			lastAt = r.t.Created
		}
		done, allDone := 0, len(kids) > 0
		busy := false
		for _, s := range kids {
			st := v.status(s)
			switch st {
			case statusCompleted:
				done++
			case statusCancelled:
				allDone = false
			default:
				allDone = false
				busy = true
			}
			if s.t.Updated.After(lastAt) {
				lastAt = s.t.Updated
			}
			if last, ok := s.last(); ok && last.t.Updated.After(lastAt) {
				lastAt = last.t.Updated
			}
		}
		closed := r.t.State != sched.Queued
		if closed {
			if now.Sub(lastAt) > orchShown {
				continue
			}
		} else if len(kids) > 0 && !busy && now.Sub(lastAt) > orchShown {
			continue
		}
		state := board.Running
		switch {
		case closed && allDone:
			state = board.Done
		case closed:
			state = board.Cancelled
		case len(kids) > 0 && !busy:
			state = board.Done
		}
		runCard := board.Card{
			ID: r.ID, Title: oneLineClip(r.Objective, 80), Body: r.Objective, Origin: orchCardOrigin,
			Assignee: "", Home: a.Identity.ID, WorkspaceID: r.Workspace, State: state,
			Note: fmt.Sprintf("编排运行，完成 %d / %d 个任务。", done, len(kids)), CreatedAt: r.t.Created,
		}
		if row, ok := rowByID[r.ID]; ok && row.Detail != "" {
			runCard.Note = row.Detail
		}
		desired[r.ID] = runCard
		var list []Mail
		if len(kids) > 0 {
			list = readMail()
		}
		for i, s := range kids {
			card := a.orchTaskCard(v, s, i, rowByID, list)
			if card.CreatedAt.IsZero() {
				card.CreatedAt = s.t.Created
			}
			desired[s.ID] = card
		}
	}

	list, err := a.Board.List()
	if err != nil {
		return
	}
	existing := map[string]board.Card{}
	localHome := map[string]bool{}
	for _, c := range list {
		if isOrchestrationCard(c) {
			localHome[c.ID] = c.Home == a.Identity.ID
			if localHome[c.ID] {
				existing[c.ID] = c
			}
		}
	}
	changed := false
	for id := range existing {
		if _, ok := desired[id]; ok {
			continue
		}
		// Only this home's mirror; another device's copy is not ours to delete.
		if localHome[id] {
			if err := a.Board.Delete(id); err == nil {
				changed = true
			}
		}
	}
	for id, want := range desired {
		if old, ok := existing[id]; ok {
			if orchCardEqual(old, want) {
				continue
			}
			out, err := a.Board.Update(id, func(c *board.Card) error {
				applyOrchCard(c, want)
				return nil
			})
			if err == nil && !reflect.DeepEqual(out, old) {
				changed = true
			}
			continue
		}
		if local, seen := localHome[id]; seen && !local {
			continue // another home owns this card id
		}
		if _, err := a.Board.Put(want); err == nil {
			changed = true
		}
	}
	if changed {
		a.boardChanged()
	}
}

// orchCardEqual compares what orchestration owns without tripping over
// values JSON changes on the way to disk: time locations and monotonic
// readings (compared by instant) and nil vs empty slices.
func orchCardEqual(old, want board.Card) bool {
	if old.Title != want.Title || old.Body != want.Body || old.Origin != want.Origin ||
		old.Assignee != want.Assignee || old.Home != want.Home || old.WorkspaceID != want.WorkspaceID ||
		old.Worktree != want.Worktree || old.State != want.State || old.ParentID != want.ParentID ||
		old.Depth != want.Depth || old.Order != want.Order || old.Device != want.Device ||
		old.Question != want.Question || old.Note != want.Note {
		return false
	}
	if old.Checker != "" || len(old.Checks) != 0 || old.CheckAt != nil || old.Review ||
		old.Delivered || old.Pending || old.Hand != nil || old.Deliverable != nil ||
		old.PendingProjectDir != "" || old.Automation != "" || old.Due != nil || old.Project != nil {
		return false
	}
	if !slicesEqual(old.Needs, want.Needs) {
		return false
	}
	if len(old.Runs) != len(want.Runs) {
		return false
	}
	for i := range old.Runs {
		a, b := old.Runs[i], want.Runs[i]
		if a.Device != b.Device || a.Reason != b.Reason || !a.Started.Equal(b.Started) ||
			!a.Ended.Equal(b.Ended) || a.Tokens != b.Tokens || a.Result != b.Result {
			return false
		}
	}
	if len(old.Answers) != len(want.Answers) {
		return false
	}
	for i := range old.Answers {
		a, b := old.Answers[i], want.Answers[i]
		if a.ID != b.ID || a.Text != b.Text || a.Delivered != b.Delivered || !a.At.Equal(b.At) {
			return false
		}
	}
	return true
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// applyOrchCard copies the fields orchestration owns onto an existing card,
// keeping the store's timestamps and anything a person added (comments).
func applyOrchCard(c *board.Card, want board.Card) {
	c.Title, c.Body, c.Origin = want.Title, want.Body, want.Origin
	c.Assignee, c.Home, c.WorkspaceID, c.Worktree = want.Assignee, want.Home, want.WorkspaceID, want.Worktree
	c.State, c.ParentID, c.Depth, c.Order = want.State, want.ParentID, want.Depth, want.Order
	c.Device = want.Device
	c.Needs = slices.Clone(want.Needs)
	c.Runs = slices.Clone(want.Runs)
	c.Question = want.Question
	c.Answers = slices.Clone(want.Answers)
	c.Note = want.Note
	// Orchestration cards are never delivered to a bot, handed out, or
	// accepted by a checker.
	c.Checker, c.Checks, c.CheckAt, c.Review = "", nil, nil, false
	c.Delivered, c.Pending, c.Hand = false, false, nil
	c.Deliverable, c.PendingProjectDir, c.Automation, c.Due, c.Project = nil, "", "", nil, nil
}

func (a *App) orchTaskCard(v *orchView, s *orchTaskState, order int, rowByID map[string]PanelTask, mail []Mail) board.Card {
	c := board.Card{
		ID: s.ID, Title: s.Title, Body: s.Spec, Origin: orchCardOrigin,
		Assignee: "", Home: a.Identity.ID, WorkspaceID: s.Workspace,
		ParentID: s.Run, Depth: 1, Order: order, CreatedAt: s.t.Created,
	}
	if s.Parent != "" {
		c.ParentID = s.Parent
		c.Depth = 2
	}
	if deps := v.taskDeps(s); len(deps) > 0 {
		c.Needs = slices.Clone(deps)
	}
	if last, tried := s.last(); tried {
		if tree := a.workerTree(last.Job); tree != nil {
			c.Worktree = tree.Name
		}
	}
	for _, d := range s.tries {
		c.Runs = append(c.Runs, a.orchCardRun(v, d))
	}
	c.State = a.orchTaskCardState(v, s)
	c.Question, c.Answers = a.orchTaskQuestionAnswers(s, mail)
	if row, ok := rowByID[s.ID]; ok && row.Detail != "" {
		c.Note = row.Detail
	} else if s.note != nil {
		c.Note = s.note.Note
	}
	return c
}

func (a *App) orchTaskCardState(v *orchView, s *orchTaskState) string {
	switch v.status(s) {
	case statusCompleted:
		return board.Done
	case statusFailed:
		return board.Failed
	case statusCancelled:
		return board.Cancelled
	case statusBlocked:
		return board.Waiting
	case statusDispatched:
		if last, ok := s.last(); ok && last.t.State == sched.Queued {
			return board.Queued
		}
		return board.Running
	default:
		return board.Queued
	}
}

func (a *App) orchCardRun(v *orchView, d orchDispatch) board.Run {
	device := d.t.Device
	if device == "" {
		device = a.Identity.ID
	}
	started := d.t.Created
	if n := len(d.t.Runs); n > 0 && !d.t.Runs[0].Started.IsZero() {
		started = d.t.Runs[0].Started
	}
	ended := time.Time{}
	if n := len(d.t.Runs); n > 0 && !d.t.Runs[n-1].Ended.IsZero() {
		ended = d.t.Runs[n-1].Ended
	}
	if !d.active() && ended.IsZero() {
		ended = d.t.Updated
	}
	reason := d.end.Outcome
	if reason == "" {
		reason = a.dispatchState(v, d, nil)
	}
	result := d.end.Text
	if result == "" && !d.active() {
		result = d.end.Outcome
	}
	return board.Run{Device: device, Reason: reason, Started: started, Ended: ended, Tokens: d.t.Tokens, Result: result}
}

// orchTaskQuestionAnswers maps open gates and worker questions to the card,
// and answered ones to the card's answers.
func (a *App) orchTaskQuestionAnswers(s *orchTaskState, mail []Mail) (string, []board.Answer) {
	var questions []string
	var answers []board.Answer
	for _, g := range s.gates {
		if g.open {
			questions = append(questions, g.Question)
		} else if g.Answer != "" {
			answers = append(answers, board.Answer{ID: g.ID, Text: g.Answer, At: g.at})
		}
	}
	if len(questions) == 0 {
		if ask, ok := openAskMail(s, mail); ok {
			questions = append(questions, cmpOr(ask.Body, ask.Subject))
		}
	}
	// Replies to a worker's ask are the owner's answers on the task too.
	dispatches := map[string]bool{}
	for _, d := range s.tries {
		dispatches["dispatch:"+d.ID] = true
	}
	for _, m := range mail {
		if m.Type != mailQuestion || m.ReplyTo != "" || !dispatches[m.From] {
			continue
		}
		for _, reply := range mail {
			if reply.ReplyTo == m.ID && reply.Body != "" {
				answers = append(answers, board.Answer{ID: reply.ID, Text: reply.Body, At: reply.At})
			}
		}
	}
	if len(questions) == 0 {
		return "", answers
	}
	return strings.Join(questions, "\n\n"), answers
}

// openAskMail is the latest unanswered decision_gate mail from the task's
// last dispatch, as the old read-only row showed it.
func openAskMail(s *orchTaskState, mail []Mail) (Mail, bool) {
	last, ok := s.last()
	if !ok {
		return Mail{}, false
	}
	from := "dispatch:" + last.ID
	replied := map[string]bool{}
	for _, m := range mail {
		if m.ReplyTo != "" {
			replied[m.ReplyTo] = true
		}
	}
	var latest Mail
	found := false
	for _, m := range mail {
		if m.Type == mailQuestion && m.ReplyTo == "" && m.From == from && !replied[m.ID] {
			latest, found = m, true
		}
	}
	return latest, found
}

// orchestrationCardAction turns an owner action on an orchestration card
// into the orchestration command that already does it.
func (a *App) orchestrationCardAction(ctx context.Context, c board.Card, req mesh.CardUpdateRequest) (board.Card, error) {
	if req.Action == "retry" {
		if err := a.editOrchestration(c.ID, map[string]any{"action": "retry"}); err != nil {
			return c, err
		}
		if out, err := a.Board.Get(c.ID); err == nil {
			return out, nil
		}
		return c, nil
	}
	err := func() error {
		a.orch.mu.Lock()
		defer a.orch.mu.Unlock()
		v, err := a.orchestrated()
		if err != nil {
			return err
		}
		if _, ok := v.run(c.ID); ok {
			switch req.Action {
			case "cancel", "close":
				return a.closeRun(v, c.ID, "user")
			default:
				return errCard("编排运行卡片只能取消")
			}
		}
		if s := v.byTask[c.ID]; s != nil {
			switch {
			case isAnswerAction(req.Action):
				return a.answerTaskCardAction(v, s, req.Action, req.Text)
			case req.Action == "cancel" || req.Action == "stop":
				return a.stopTaskCard(v, s)
			default:
				return errCard("编排任务卡片不能这样操作")
			}
		}
		if t, ok := v.db.Get(c.ID); ok && t.Kind == orchGateKind {
			if req.Action == "answer" {
				_, err := a.answerGate(v, c.ID, "user", req.Text)
				return err
			}
		}
		return errCard("编排卡片不在了")
	}()
	a.refreshOrchestration()
	if err != nil {
		return c, err
	}
	if out, gerr := a.Board.Get(c.ID); gerr == nil {
		return out, nil
	}
	return c, nil
}

func isAnswerAction(action string) bool {
	return action == "answer" || action == "approve" || action == "reject" || strings.HasPrefix(action, "answer:")
}

func (a *App) answerTaskCardAction(v *orchView, s *orchTaskState, action, text string) error {
	if action == "answer" {
		return a.answerTaskCard(v, s, text)
	}
	open := s.openGates()
	if len(open) == 0 {
		return errCard("这张卡片没有要回答的问题")
	}
	g := open[0]
	answer := ""
	switch {
	case action == "approve":
		answer = "同意"
	case action == "reject":
		answer = "不同意"
	default:
		var i int
		if _, err := fmt.Sscanf(action, "answer:%d", &i); err != nil || i < 0 {
			return fmt.Errorf("决策门没有这个选项")
		}
		for _, cand := range open {
			if i < len(cand.Options) {
				g, answer = cand, cand.Options[i]
				break
			}
		}
		if answer == "" {
			return fmt.Errorf("决策门没有这个选项")
		}
	}
	_, err := a.answerGate(v, g.ID, "user", answer)
	return err
}

func (a *App) answerTaskCard(v *orchView, s *orchTaskState, text string) error {
	if err := checkText("答复", text); err != nil {
		return err
	}
	open := s.openGates()
	if len(open) > 0 {
		g := open[0]
		for _, cand := range open {
			if len(cand.Options) == 0 || slices.Contains(cand.Options, text) {
				g = cand
				break
			}
		}
		_, err := a.answerGate(v, g.ID, "user", text)
		return err
	}
	if ask, ok := openAskMail(s, a.mailbox().List()); ok {
		return a.replyToAsk(v, ask, "user", text)
	}
	return errCard("这张卡片没有要回答的问题")
}

func (a *App) replyToAsk(v *orchView, old Mail, by, body string) error {
	if err := checkText("答复", body); err != nil {
		return err
	}
	if d, ok := v.dispatch(old.From); ok {
		if err := v.reachable(d); err != nil {
			return err
		}
	}
	id := requestID("msg_", "card/"+old.ID+"/"+body)
	m, err := a.mailbox().Send(Mail{ID: id, Run: old.Run, From: by, To: old.From, Type: mailStatus, Task: old.Task, Dispatch: old.Dispatch,
		Subject: "答复：" + oneLineClip(old.Subject, 80), Body: body, ReplyTo: old.ID, Thread: cmpOr(old.Thread, old.ID)})
	if err != nil {
		return err
	}
	return a.mailbox().Ack("reply/"+m.ID, old.ID)
}

// stopTask stops a task's live dispatch, or with cancel, cancels a task
// that still waits. Both the board card and the command path use it, so a
// click and `worker-stop`/cancel mean the same thing.
func (a *App) stopTask(v *orchView, s *orchTaskState, cancel bool) (bool, error) {
	last, ok := s.last()
	if ok && last.active() {
		if err := a.stopWorker(v, last, "用户停止"); err != nil {
			return true, err
		}
		_, err := a.mailbox().Send(Mail{ID: "stopped_" + last.ID, Run: s.Run, From: "user", To: last.Job.By, Type: mailEscalation, Task: s.ID, Dispatch: last.ID,
			Subject: "用户停掉了执行者：" + s.Title, Body: "没有得到用户同意前，不要再派这个任务。"})
		return true, err
	}
	if cancel && s.t.State == sched.Queued {
		_, err := v.db.Cancel("cancel/"+s.ID, s.ID)
		if errors.Is(err, sched.ErrState) || errors.Is(err, sched.ErrConflict) {
			return true, nil
		}
		return true, err
	}
	return false, nil
}

func (a *App) stopTaskCard(v *orchView, s *orchTaskState) error {
	_, err := a.stopTask(v, s, true)
	return err
}
