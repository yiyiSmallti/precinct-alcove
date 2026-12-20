// Package activity keeps 新完成: a line for each turn of a task that ended
// (done, failed or stopped), newest first, until the user clears it.
//
// It keeps no read state of its own. Whether a line is unread is the task's
// own Unread flag (tasks.Task, the sidebar's 有新消息), read through the
// newest line of the task: one state for the sidebar, the menu's 标记为未读,
// this feed and the phone.
package activity

import (
	"crypto/rand"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// How a turn ended.
const (
	Done    = "done"
	Failed  = "failed"
	Stopped = "stopped"
)

// Max is how many lines the feed keeps; older ones fall off.
const Max = 200

// Preview limits: lines kept, runes per line, runes in all.
const (
	previewLines    = 3
	previewLineMax  = 160
	previewTotalMax = 360
)

// Entry is one ended turn of a task.
type Entry struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspaceId"`
	Task      string    `json:"taskId"`
	Title     string    `json:"title"`
	Who       string    `json:"who,omitempty"` // the executor, as the window names it
	Outcome   string    `json:"outcome"`       // Done, Failed or Stopped
	Preview   string    `json:"preview,omitempty"`
	At        time.Time `json:"at"`
}

// Store is the feed on disk.
type Store struct {
	Path string
	mu   sync.Mutex
}

type file struct {
	Entries []Entry `json:"entries"`
}

func (s *Store) load() (file, error) {
	var f file
	err := fsutil.ReadJSON(s.Path, &f)
	return f, err
}

func (s *Store) edit(fn func(*file)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	fn(&f)
	return fsutil.WriteJSON(s.Path, f, 0o600)
}

// List is the feed, newest first.
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	return f.Entries, err
}

// Add puts e at the top of the feed, giving it an id when it has none, and
// returns it as kept.
func (s *Store) Add(e Entry) (Entry, error) {
	if e.ID == "" {
		e.ID = NewID()
	}
	err := s.edit(func(f *file) {
		f.Entries = Prepend(f.Entries, e)
	})
	return e, err
}

// NewID is a new line's id.
func NewID() string { return rand.Text() }

// Save replaces the feed with list (newest first), at most Max of it.
func (s *Store) Save(list []Entry) error {
	return s.edit(func(f *file) {
		f.Entries = list[:min(len(list), Max)]
	})
}

// Remove drops the lines drop says to.
func (s *Store) Remove(drop func(Entry) bool) error {
	return s.edit(func(f *file) {
		out := f.Entries[:0]
		for _, e := range f.Entries {
			if !drop(e) {
				out = append(out, e)
			}
		}
		f.Entries = out
	})
}

// Prepend is list with e on top, at most Max long.
func Prepend(list []Entry, e Entry) []Entry {
	out := make([]Entry, 0, min(len(list)+1, Max))
	out = append(out, e)
	for _, x := range list {
		if len(out) == Max {
			break
		}
		out = append(out, x)
	}
	return out
}

// Unread says which lines of list (newest first) are unread: the newest
// line of each task whose Unread flag is set. A task's older turns were
// news before its newest one; opening the task reads them all.
func Unread(list []Entry, unread func(ws, task string) bool) []bool {
	out := make([]bool, len(list))
	seen := map[[2]string]bool{}
	for i, e := range list {
		k := [2]string{e.Workspace, e.Task}
		if seen[k] {
			continue
		}
		seen[k] = true
		out[i] = unread(e.Workspace, e.Task)
	}
	return out
}

// Newest reports whether e is the newest line of its task in list (newest
// first): the one that carries the task's unread state.
func Newest(list []Entry, e Entry) bool {
	for _, x := range list {
		if x.Workspace == e.Workspace && x.Task == e.Task {
			return x.ID == e.ID
		}
	}
	return false
}

// Preview is the head of a reply: its first non-empty lines, each and all
// of them cut short with an ellipsis.
func Preview(text string) string {
	var lines []string
	total := 0
	cut := false
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(lines) == previewLines || total >= previewTotalMax {
			cut = true
			break
		}
		room := min(previewLineMax, previewTotalMax-total)
		if utf8.RuneCountInString(line) > room {
			line = string([]rune(line)[:room]) + "…"
		}
		total += utf8.RuneCountInString(line)
		lines = append(lines, line)
	}
	if cut && len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "…") {
		lines[len(lines)-1] += "…"
	}
	return strings.Join(lines, "\n")
}
