package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// An agent says where it is in one line (`alcove task note`): the sidebar
// and the board show it under the task. A newer line replaces it; it stays
// past the end of the turn and goes when the next turn starts.

const (
	maxProgress      = 200
	maxProgressStage = 20
	// progressSettles is how long after a line the task may still read as
	// at rest: its state comes a moment after the turn began.
	progressSettles = 5 * time.Second
)

// TaskProgress is the latest line an agent wrote about its own task.
type TaskProgress struct {
	Workspace string    `json:"workspace"`
	Session   string    `json:"session"`
	Note      string    `json:"note"`
	Stage     string    `json:"stage,omitempty"`
	At        time.Time `json:"at"`
	// Rested is when the task was last seen at rest after the line came:
	// the turn it was written in is over, and the next one clears it.
	Rested time.Time `json:"rested,omitzero"`
}

type progressState struct {
	mu     sync.Mutex
	loaded bool
	notes  map[string]TaskProgress // workspace + "\x00" + session
}

func progressKey(ws, sid string) string { return ws + "\x00" + sid }

func (a *App) progressPath() string { return filepath.Join(a.Layout.Root, "task-progress.json") }

// progressNotes is the map, read from disk the first time; a.progress.mu
// is held.
func (a *App) progressNotes() map[string]TaskProgress {
	p := &a.progress
	if !p.loaded {
		p.loaded = true
		var list []TaskProgress
		if err := fsutil.ReadJSON(a.progressPath(), &list); err != nil && !os.IsNotExist(err) {
			list = nil
		}
		p.notes = map[string]TaskProgress{}
		for _, n := range list {
			p.notes[progressKey(n.Workspace, n.Session)] = n
		}
	}
	return p.notes
}

// saveProgress writes the map; a.progress.mu is held.
func (a *App) saveProgress() error {
	list := make([]TaskProgress, 0, len(a.progress.notes))
	for _, n := range a.progress.notes {
		list = append(list, n)
	}
	return fsutil.WriteJSON(a.progressPath(), list, 0o600)
}

// TaskProgress is the line shown for a task, if there is one.
func (a *App) TaskProgress(ws, sid string) (TaskProgress, bool) {
	a.progress.mu.Lock()
	defer a.progress.mu.Unlock()
	n, ok := a.progressNotes()[progressKey(ws, sid)]
	return n, ok
}

// checkProgress is why a line cannot be shown, nil when it can.
func checkProgress(note, stage string) error {
	switch {
	case note == "":
		return refuse("invalid_argument", "", "进度不能为空")
	case strings.ContainsAny(note, "\r\n") || strings.ContainsAny(stage, "\r\n"):
		return refuse("invalid_argument", "写成一行", "进度和阶段只能有一行")
	case len([]rune(note)) > maxProgress:
		return refuse("invalid_argument", "只写现在做到哪一步", "进度最多 %d 字，现在 %d 字", maxProgress, len([]rune(note)))
	case len([]rune(stage)) > maxProgressStage:
		return refuse("invalid_argument", "", "--stage 最多 %d 字", maxProgressStage)
	}
	return nil
}

// SetTaskProgress replaces the task's line.
func (a *App) SetTaskProgress(ws, sid, note, stage string) (TaskProgress, error) {
	note, stage = strings.TrimSpace(note), strings.TrimSpace(stage)
	if err := checkProgress(note, stage); err != nil {
		return TaskProgress{}, err
	}
	n := TaskProgress{Workspace: ws, Session: sid, Note: note, Stage: stage, At: a.now()}
	a.progress.mu.Lock()
	a.progressNotes()[progressKey(ws, sid)] = n
	err := a.saveProgress()
	a.progress.mu.Unlock()
	if err != nil {
		return n, err
	}
	a.panelChanged()
	return n, nil
}

// ageProgress lets the lines of tasks whose next turn has begun go, and
// those of tasks no longer listed. It runs with the orchestration step.
func (a *App) ageProgress() {
	a.progress.mu.Lock()
	notes := a.progressNotes()
	if len(notes) == 0 {
		a.progress.mu.Unlock()
		return
	}
	all := make(map[string]TaskProgress, len(notes))
	for k, n := range notes {
		all[k] = n
	}
	a.progress.mu.Unlock()

	infos, now := a.terminalInfos(), a.now()
	changed := map[string]*TaskProgress{} // nil: gone
	for k, n := range all {
		if _, ok := a.Tasks.Get(n.Workspace, n.Session); !ok {
			changed[k] = nil
			continue
		}
		switch a.sessionState(infos, n.Workspace, n.Session).State {
		case "running", "waiting", "launching":
			if !n.Rested.IsZero() {
				changed[k] = nil
			}
		default:
			if n.Rested.IsZero() && now.Sub(n.At) >= progressSettles {
				n.Rested = now
				changed[k] = &n
			}
		}
	}
	if len(changed) == 0 {
		return
	}
	a.progress.mu.Lock()
	gone := false
	for k, n := range changed {
		// Only what was read: a line written meanwhile stays.
		if cur, ok := notes[k]; !ok || !cur.At.Equal(all[k].At) {
			continue
		}
		if n == nil {
			delete(notes, k)
			gone = true
		} else {
			notes[k] = *n
		}
	}
	_ = a.saveProgress()
	a.progress.mu.Unlock()
	if gone {
		a.panelChanged()
	}
}

func init() {
	orchWrite("task note", func(q *controlCall, v *orchView, c orchCaller) (any, error) {
		if c.Session == "" {
			return nil, refuse("task_unknown", "在 Alcove 开的会话或终端里运行，或用 --from session:<会话 ID> 指明", "认不出你在哪个会话里")
		}
		note := strings.TrimSpace(strings.Join(q.Args, " "))
		n, err := q.a.SetTaskProgress(c.Workspace, c.Session, note, q.str("stage"))
		if err != nil {
			return nil, err
		}
		// A worker's line is its task's progress for the coordinator too.
		if d, ok := v.dispatch(c.Dispatch); ok {
			line := n.Note
			if n.Stage != "" {
				line = "[" + n.Stage + "] " + line
			}
			if err := q.a.updateTask(v, c, q.Request, d.Job.Task, taskUpdate{Note: line}); err != nil {
				return nil, err
			}
		}
		return map[string]any{"task": n.Session, "note": n.Note, "stage": n.Stage, "at": n.At}, nil
	})
}
