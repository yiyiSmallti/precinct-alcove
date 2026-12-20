package tasks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// What a task keeps beside its transcript for rewinding and forking on an
// executor other than Index:
//   - its seed: the conversation a rebuilt session (Task.Rebuilt) has to
//     be told in its first message, until that message is sent;
//   - its marks: which file snapshot (chatcheckpoint) was taken before
//     each message the user sent, in order.

func (s *Store) seedPath(ws, id string) string {
	return filepath.Join(s.Dir, safe(ws), "seed", safe(id)+".md")
}

func (s *Store) marksPath(ws, id string) string {
	return filepath.Join(s.Dir, safe(ws), "marks", safe(id)+".json")
}

// SaveSeed keeps the history the first message of task id carries.
func (s *Store) SaveSeed(ws, id, text string) error {
	if s.Dir == "" {
		return nil
	}
	p := s.seedPath(ws, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(p, []byte(text), 0o600)
}

// Seed is the history still to be sent with task id's next message; ""
// when there is none.
func (s *Store) Seed(ws, id string) string {
	if s.Dir == "" {
		return ""
	}
	b, err := os.ReadFile(s.seedPath(ws, id))
	if err != nil {
		return ""
	}
	return string(b)
}

// DropSeed forgets the history once it went out.
func (s *Store) DropSeed(ws, id string) {
	if s.Dir != "" {
		_ = os.Remove(s.seedPath(ws, id))
	}
}

// ChatMark is a file snapshot taken before a message: its id, and the
// message as the user wrote it.
type ChatMark struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// maxMarks bounds a task's marks; the oldest go first (their snapshots
// expire long before).
const maxMarks = 500

// AddChatMark notes that snapshot id was taken before text was sent to
// task id.
func (s *Store) AddChatMark(ws, id string, m ChatMark) error {
	if s.Dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.marksPath(ws, id)
	var all []ChatMark
	if err := fsutil.ReadJSON(p, &all); err != nil && !errors.Is(err, fs.ErrNotExist) {
		all = nil
	}
	all = append(all, m)
	if len(all) > maxMarks {
		all = all[len(all)-maxMarks:]
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(p, all, 0o600)
}

// ChatMarks are task id's marks, oldest first.
func (s *Store) ChatMarks(ws, id string) []ChatMark {
	if s.Dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []ChatMark
	_ = fsutil.ReadJSON(s.marksPath(ws, id), &all)
	return all
}

// SetChatMarks replaces task id's marks (a rewound task keeps those of
// the messages before the cut).
func (s *Store) SetChatMarks(ws, id string, all []ChatMark) error {
	if s.Dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.marksPath(ws, id)
	if len(all) == 0 {
		err := os.Remove(p)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(p, all, 0o600)
}

func (s *Store) dropChatFiles(ws, id string) {
	_ = os.Remove(s.seedPath(ws, id))
	_ = os.Remove(s.marksPath(ws, id))
}
