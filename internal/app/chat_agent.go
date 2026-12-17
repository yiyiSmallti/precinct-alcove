package app

import (
	"context"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/chatcheckpoint"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Rewinding and forking a conversation on an executor other than Index
// (Claude Code, Codex, Pi, dsh and the rest). Alcove does not hold their
// agents' sessions, so a rewind, like a fork, is a new session that takes
// the old one's place:
//   - the executor forks its agent's session at the turn, when it can
//     (session/fork, see alrt.ForkRequest);
//   - otherwise the new session is rebuilt: its first message carries the
//     conversation up to the cut (agents.WithRebuild), and the task says so
//     (Task.Rebuilt).
//
// The conversation the window shows is Alcove's own transcript, cut at the
// same row. Files go back with chatcheckpoint, as for Index: a snapshot is
// taken before each message the user sends, and Store.ChatMarks ties it to
// the message.

// forkTimeout bounds starting the old session's executor and its fork.
const forkTimeout = 30 * time.Second

// planAgentChat is PlanChat for a task of another executor.
func (a *App) planAgentChat(ws string, source tasks.Task, snap events.Snapshot, at int) (*ChatBranch, error) {
	if source.IsTerminal() || source.RuntimeKind() == tasks.RuntimeTerminal || source.Source != "" || !chatID.MatchString(source.ID) || at < 0 || at >= len(snap.Entries) {
		return nil, errChatChanged
	}
	kind := snap.Entries[at].Kind
	if kind != events.User && kind != events.Assistant {
		return nil, errChatChanged
	}
	p := &ChatBranch{ws: ws, source: source, agent: true, Rewind: kind == events.User}
	stop := at
	if !p.Rewind {
		for stop++; stop < len(snap.Entries) && snap.Entries[stop].Kind != events.User; stop++ {
		}
	}
	kept := make([]*events.Entry, 0, stop)
	for i := range snap.Entries[:stop] {
		kept = append(kept, &snap.Entries[i])
	}
	// The executor's session has the turns from its first message on: a
	// rebuilt task's rows before that came from the task it began from.
	first := 0
	if source.Rebuilt {
		first = -1
		for i, e := range snap.Entries {
			if e.Kind == events.User && agents.IsRebuilt(e.Text) {
				first = i
				break
			}
		}
	}
	for i, e := range snap.Entries {
		if e.Kind != events.User || first < 0 || i < first {
			continue
		}
		if i < stop {
			p.keepTurns++
		} else {
			p.dropTurns++
		}
	}
	if first < 0 || first >= stop {
		p.keepTurns = 0
	}
	p.brief = agents.RebuildBrief(kept)
	marks := matchMarks(snap.Entries, a.Tasks.ChatMarks(ws, source.ID))
	for i, id := range marks {
		if i >= stop {
			break
		}
		if id != "" {
			p.marks = append(p.marks, markAt(a.Tasks.ChatMarks(ws, source.ID), id))
		}
	}
	if p.Rewind {
		p.MessageID = marks[at]
	}
	p.snapshot = events.Snapshot{Title: snap.Title, Entries: append([]events.Entry(nil), snap.Entries[:stop]...)}
	if p.Rewind {
		p.snapshot.UsageLog = snap.UsageLog
	}
	return p, nil
}

func markAt(all []tasks.ChatMark, id string) tasks.ChatMark {
	for _, m := range all {
		if m.ID == id {
			return m
		}
	}
	return tasks.ChatMark{ID: id}
}

// matchMarks gives each user row of entries the snapshot taken before it,
// "" for none: the marks are in the order the messages went out, and a
// row shows the message with what Alcove put before it (pinned notes, a
// rebuilt session's history).
func matchMarks(entries []events.Entry, marks []tasks.ChatMark) []string {
	out := make([]string, len(entries))
	next := 0
	for i, e := range entries {
		if e.Kind != events.User {
			continue
		}
		text := strings.TrimSpace(agents.StripRebuild(e.Text))
		for j := next; j < len(marks); j++ {
			want := strings.TrimSpace(marks[j].Text)
			if want != "" && (text == want || strings.HasSuffix(text, "\n"+want)) {
				out[i], next = marks[j].ID, j+1
				break
			}
		}
	}
	return out
}

// forkAgent asks the source's executor to fork its session; "" with an
// error when it cannot, and the new session is rebuilt.
func (a *App) forkAgent(p *ChatBranch, newID string) (string, error) {
	if p.keepTurns == 0 || a.Runtimes == nil || a.Workspaces == nil || a.Tasks.Seed(p.ws, p.source.ID) != "" {
		return "", alrt.ErrForkUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), forkTimeout)
	defer cancel()
	source := p.source
	proc, err := a.OpenTaskRuntime(ctx, p.ws, &source)
	if err != nil {
		return "", err
	}
	if _, err := proc.ResumeAgent(ctx, source.ID, source.AgentSession); err != nil {
		return "", err
	}
	return proc.ForkSession(ctx, alrt.ForkRequest{SessionID: source.ID, NewSessionID: newID, KeepTurns: p.keepTurns, DropTurns: p.dropTurns})
}

// publishAgentChat is publishChat for a task of another executor. next is
// what was published.
func (a *App) publishAgentChat(p *ChatBranch, next *tasks.Task, restore *chatcheckpoint.Restore) error {
	next.Rebuilt, next.AgentSession = false, ""
	if p.brief != "" {
		agent, err := a.forkAgent(p, next.ID)
		if err != nil {
			next.Rebuilt = true
		} else {
			next.AgentSession = agent
		}
	}
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	if wt := p.source.Worktree; wt != nil {
		release, err := a.spaceUse.acquire(wt.Path, false)
		if err != nil {
			return err
		}
		defer release()
	}
	undo := func() {
		a.Tasks.DropSeed(p.ws, next.ID)
		_ = a.Tasks.SetChatMarks(p.ws, next.ID, nil)
	}
	if next.Rebuilt {
		if err := a.Tasks.SaveSeed(p.ws, next.ID, p.brief); err != nil {
			return err
		}
	}
	if err := a.Tasks.SetChatMarks(p.ws, next.ID, p.marks); err != nil {
		undo()
		return err
	}
	commit := func() error {
		return a.Tasks.PublishChat(p.ws, p.source, *next, p.Rewind, p.snapshot)
	}
	var err error
	if restore != nil {
		err = restore.Apply(commit)
	} else {
		err = commit()
	}
	if err != nil {
		undo()
	}
	return err
}

// RebuiltPrompt is text as task sid's executor is to get it: with the
// history of a rebuilt session before its first message. sent forgets the
// history once the message went.
func (a *App) RebuiltPrompt(ws, sid, text string) (prompt string, sent func()) {
	if a == nil || a.Tasks == nil {
		return text, func() {}
	}
	brief := a.Tasks.Seed(ws, sid)
	if brief == "" {
		return text, func() {}
	}
	return agents.WithRebuild(brief, text), func() { a.Tasks.DropSeed(ws, sid) }
}

// MarkChatFiles ties the file snapshot id, taken before text was sent to
// task sid, to the message.
func (a *App) MarkChatFiles(ws, sid, id, text string) {
	if id == "" || a.Tasks == nil {
		return
	}
	_ = a.Tasks.AddChatMark(ws, sid, tasks.ChatMark{ID: id, Text: text})
}
