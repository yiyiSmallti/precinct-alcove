package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/chatcheckpoint"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

var chatID = regexp.MustCompile("^chat-[a-zA-Z0-9_-]{1,120}$")
var errChatChanged = errors.New("会话记录与当前对话不一致，请重新打开后再试")

func (a *App) ChatFiles(dir string) chatcheckpoint.Store {
	return chatcheckpoint.Store{Home: a.Layout.Root, Dir: dir}
}

// Index keeps resumed sessions in memory. Always seed a fresh id, including
// on rewind, so no live process can silently reintroduce the discarded tail.
type ChatBranch struct {
	source    tasks.Task
	ws        string
	log       string
	prefix    []byte
	size      int64
	snapshot  events.Snapshot
	Rewind    bool
	MessageID string
	// Another executor's task (chat_agent.go): the turns of its session
	// kept and dropped, the history a rebuilt session is told, and the
	// file snapshots of the messages kept.
	agent                bool
	keepTurns, dropTurns int
	brief                string
	marks                []tasks.ChatMark
	// Next is the task as published.
	Next tasks.Task
}

// Agent reports whether the plan is of another executor's task.
func (p *ChatBranch) Agent() bool { return p.agent }

func (a *App) chatLog(id string) string {
	return filepath.Join(a.Layout.IndexHome(), "sessions", id, "events.jsonl")
}

// PlanChat matches the selected row against durable events, not just the
// text of a possibly repeated prompt. A fork keeps the whole of the reply's
// turn, with tool results, expanded skills and compaction checkpoints
// verbatim; the caller never offers a reply still being written.
func (a *App) PlanChat(ws string, source tasks.Task, snap events.Snapshot, at int) (*ChatBranch, error) {
	if source.RuntimeKind() != "index" {
		return a.planAgentChat(ws, source, snap, at)
	}
	if source.RuntimeKind() != "index" || source.IsTerminal() || source.Source != "" || !chatID.MatchString(source.ID) || at < 0 || at >= len(snap.Entries) {
		return nil, errChatChanged
	}
	kind := snap.Entries[at].Kind
	if kind != events.User && kind != events.Assistant {
		return nil, errChatChanged
	}
	p := &ChatBranch{ws: ws, source: source, log: a.chatLog(source.ID), Rewind: kind == events.User}
	f, err := os.Open(p.log)
	if err != nil {
		return nil, fmt.Errorf("无法读取 Index 会话：%w", err)
	}
	defer f.Close()
	const limit = 128 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, errors.New("会话记录过长，不能安全地截取上下文")
	}
	p.size = int64(len(raw))
	// The log is cut right before a message of the user's: the selected one
	// to rewind, or the one after the selected reply to fork. Index takes a
	// message only between steps, so nothing is left half done before it.
	stop := at
	if !p.Rewind {
		for stop++; stop < len(snap.Entries) && snap.Entries[stop].Kind != events.User; stop++ {
		}
	}
	cursor, end, seq, cut, cutSeq := 0, 0, 0, -1, 0
	replay := events.NewSession(source.ID)
	for pos := 0; pos < len(raw); {
		start := pos
		line, _, _ := bytes.Cut(raw[pos:], []byte{'\n'})
		pos = min(pos+len(line)+1, len(raw))
		var ev struct {
			Type string
			Seq  int
			Data struct{ ID string }
		}
		if json.Unmarshal(line, &ev) != nil {
			continue // blank, or torn by a crash: Index passes over it too
		}
		if ev.Seq <= seq {
			return nil, errChatChanged
		}
		prevSeq := seq
		seq, end = ev.Seq, pos
		if cut >= 0 || ev.Type != "user/message" && ev.Type != "assistant/message" {
			continue
		}
		before := len(replay.Entries)
		envelope := fmt.Sprintf(`{"sessionId":%q,"event":%s}`, source.ID, line)
		replay.Apply("session.event", []byte(envelope))
		for _, row := range replay.Entries[before:] {
			if row.Kind != events.User && row.Kind != events.Assistant {
				continue
			}
			// The page can have more than the log between two messages: tool
			// calls, and the part of a reply that had come when it was
			// stopped. A message of the user's is never passed over.
			for cursor < len(snap.Entries) && snap.Entries[cursor].Kind != events.User &&
				(snap.Entries[cursor].Kind != row.Kind || snap.Entries[cursor].Text != row.Text) {
				cursor++
			}
			if row.Kind == events.User && cursor == stop {
				cut, cutSeq = start, prevSeq
				if p.Rewind {
					p.MessageID = ev.Data.ID
				}
				// Sent after the page was read, to a task being forked.
				if cursor == len(snap.Entries) {
					break
				}
			}
			if cursor >= len(snap.Entries) || snap.Entries[cursor].Kind != row.Kind || snap.Entries[cursor].Text != row.Text {
				return nil, errChatChanged
			}
			cursor++
		}
		if cut >= 0 && !p.Rewind {
			break
		}
	}
	if cut < 0 && !p.Rewind && cursor > 0 && !slices.ContainsFunc(snap.Entries[cursor:], func(e events.Entry) bool { return e.Kind == events.User }) {
		cut, cutSeq = end, seq
	}
	if cut < 0 || p.Rewind && seq != snap.Seq {
		return nil, errChatChanged
	}
	p.prefix = raw[:cut]
	p.snapshot = events.Snapshot{Title: snap.Title, Entries: snap.Entries[:stop], Seq: cutSeq}
	if p.Rewind {
		// Usage already billed to this task survives a rewind. A fork must
		// not charge its inherited history a second time.
		p.snapshot.UsageLog = snap.UsageLog
	}
	return p, nil
}

// Publish is run under the shell's transcript save ordering. Files and chat
// are committed together; a failed index update rolls back the file edits.
func (a *App) PublishChat(p *ChatBranch, next tasks.Task, restore *chatcheckpoint.Restore) error {
	if !chatID.MatchString(next.ID) || next.ID == p.source.ID || restore != nil && !p.Rewind {
		return errChatChanged
	}
	var err error
	if p.agent {
		err = a.publishAgentChat(p, &next, restore)
	} else {
		err = a.publishChat(p, next, restore)
	}
	if err != nil {
		return err
	}
	p.Next = next
	if p.Rewind {
		a.live.drop(p.ws, p.source.ID)
	}
	if p.Rewind && a.Layers != nil && a.Workspaces != nil {
		// The old session's layer holds nothing that is not in the folder
		// (the shell checked); one that does after all is kept.
		if w, err := a.Workspaces.Find(p.ws); err == nil {
			_ = a.removeTaskLayer(w, p.source.ID, false)
		}
	}
	a.TasksChanged("task.chat")
	return nil
}

func (a *App) publishChat(p *ChatBranch, next tasks.Task, restore *chatcheckpoint.Restore) error {
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
	// A cleanup lets go of wtMu while its archive script runs, but holds
	// the checkout: nothing is put back in it, or begun in it, meanwhile.
	if wt := p.source.Worktree; wt != nil {
		release, err := a.spaceUse.acquire(wt.Path, false)
		if err != nil {
			return err
		}
		defer release()
	}
	log := a.chatLog(next.ID)
	if err := os.Mkdir(filepath.Dir(log), 0700); err != nil {
		return err
	}
	if err := fsutil.WriteFile(log, p.prefix, 0600); err != nil {
		return err
	}
	commit := func() error {
		if p.Rewind {
			if fi, err := os.Stat(p.log); err != nil || fi.Size() != p.size {
				return errChatChanged
			}
		}
		return a.Tasks.PublishChat(p.ws, p.source, next, p.Rewind, p.snapshot)
	}
	var err error
	if restore != nil {
		err = restore.Apply(commit)
	} else {
		err = commit()
	}
	if err != nil {
		_ = os.Remove(log)
		_ = os.Remove(filepath.Dir(log))
		return err
	}
	if p.Rewind {
		_ = os.Remove(p.log)
	}
	return nil
}

// CaptureChatFiles saves the files of dir before the message id is sent. The
// message goes out whether or not that worked; Store.Why tells later.
func (a *App) CaptureChatFiles(dir, id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ChatFiles(dir).Capture(ctx, id) == nil
}

// clearChatFiles forgets the snapshots of a folder that is gone, or that no
// workspace uses any more; repo is a folder of the same repository.
func (a *App) clearChatFiles(dir, repo string) {
	if a.Workspaces != nil {
		if list, err := a.Workspaces.All(); err != nil || slices.ContainsFunc(list, func(w workspace.Workspace) bool { return filepath.Clean(w.Dir) == filepath.Clean(dir) }) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a.ChatFiles(dir).Clear(ctx, repo)
}
