package tasks

import (
	"errors"
	"os"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// PublishChat makes an already seeded session visible in one index write.
// A rewind replaces the old record in place, without deleting its worktree.
// Any executor's task can be: Index's, and the others' (chat_agent.go).
func (s *Store) PublishChat(ws string, source, next Task, rewind bool, transcript any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	index := -1
	all := f.Workspaces[ws]
	for i, t := range all {
		if t.ID == next.ID {
			return errors.New("新会话已存在")
		}
		if t.ID == source.ID && t.Source == "" && t.RuntimeKind() == source.RuntimeKind() && t.RuntimeKind() != RuntimeTerminal && t.HandedTo == "" && t.HeldBy == "" && !t.IsTerminal() {
			index = i
			if rewind {
				next.GTD = t.GTD
				next.Pinned = t.Pinned
			}
		}
	}
	if index < 0 {
		return errors.New("任务已变化，请重新打开")
	}
	if err := s.SaveTranscript(ws, next.ID, transcript); err != nil {
		return err
	}
	if rewind {
		all[index] = next
		for i := range all {
			if all[i].ForkedFrom == source.ID {
				all[i].ForkedFrom = next.ID
			}
		}
		// Its subtasks can be in other workspaces.
		old, now := Ref{ws, source.ID}, Ref{ws, next.ID}
		for _, list := range f.Workspaces {
			for i := range list {
				if list[i].Placement.Parent == old {
					list[i].Placement.Parent = now
				}
			}
		}
	} else {
		all = append(all, next)
	}
	f.Workspaces[ws] = all
	if err := fsutil.WriteJSON(s.Path, f, 0600); err != nil {
		if s.Dir != "" {
			_ = os.Remove(s.transcript(ws, next.ID))
		}
		return err
	}
	if rewind && s.Dir != "" {
		_ = os.Remove(s.transcript(ws, source.ID))
		_ = os.Remove(s.composerPath(ws, source.ID))
		s.dropChatFiles(ws, source.ID)
	}
	return nil
}
