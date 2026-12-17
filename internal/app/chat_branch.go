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
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/chatcheckpoint"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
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
}

func (a *App) chatLog(id string) string {
	return filepath.Join(a.Layout.IndexHome(), "sessions", id, "events.jsonl")
}

// PlanChat matches the selected row against durable events, not just the
// text of a possibly repeated prompt. Fork only at a completed turn, keeping
// tool results, expanded skills and compaction checkpoints verbatim.
func (a *App) PlanChat(ws string, source tasks.Task, snap events.Snapshot, at int) (*ChatBranch, error) {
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
	cursor := 0
	seq, cut, cutSeq := 0, -1, 0
	found, open := false, false
	replay := events.NewSession(source.ID)
	for pos := 0; pos < len(raw); {
		n := bytes.IndexByte(raw[pos:], '\n')
		if n < 0 {
			return nil, errChatChanged
		}
		line := raw[pos : pos+n]
		start := pos
		pos += n + 1
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev struct {
			Type string
			Seq  int
			Data struct{ ID string }
		}
		if json.Unmarshal(line, &ev) != nil || ev.Seq <= seq {
			return nil, errChatChanged
		}
		prevSeq := seq
		seq = ev.Seq
		if ev.Type == "turn/end" {
			open = false
			if found && !p.Rewind {
				cut, cutSeq = pos, seq
				break
			}
		}
		if ev.Type != "user/message" && ev.Type != "assistant/message" {
			continue
		}
		before := len(replay.Entries)
		envelope := fmt.Sprintf(`{"sessionId":%q,"event":%s}`, source.ID, line)
		replay.Apply("session.event", []byte(envelope))
		for _, row := range replay.Entries[before:] {
			if row.Kind != events.User && row.Kind != events.Assistant {
				continue
			}
			for cursor < len(snap.Entries) && snap.Entries[cursor].Kind != events.User && snap.Entries[cursor].Kind != events.Assistant {
				cursor++
			}
			if cursor >= len(snap.Entries) || snap.Entries[cursor].Kind != row.Kind || snap.Entries[cursor].Text != row.Text {
				return nil, errChatChanged
			}
			if cursor == at {
				found = true
				if p.Rewind {
					if open {
						return nil, errors.New("运行中插入的消息不能单独回退，请选择这一轮的第一条消息")
					}
					cut, cutSeq = start, prevSeq
					p.MessageID = ev.Data.ID
				}
			} else if found && !p.Rewind {
				return nil, errors.New("请选择该轮的最后一条回复")
			}
			cursor++
		}
		open = true
	}
	if cut < 0 || p.Rewind && seq != snap.Seq {
		return nil, errChatChanged
	}
	p.prefix = raw[:cut]
	end := at
	if !p.Rewind {
		end++
	}
	p.snapshot = events.Snapshot{Title: snap.Title, Entries: snap.Entries[:end], Seq: cutSeq}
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
	a.wtMu.Lock()
	defer a.wtMu.Unlock()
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
	a.TasksChanged("task.chat")
	return nil
}

func (a *App) CaptureChatFiles(dir, id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ChatFiles(dir).Capture(ctx, id) == nil
}
