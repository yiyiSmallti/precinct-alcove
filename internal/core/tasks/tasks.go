// Package tasks keeps the list of tasks (conversations) of each workspace,
// so the sidebar can show them without starting a runtime. dsh keeps the
// conversations themselves; this is only the index: id, title, who started
// it and when it last moved.
package tasks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// Task is one conversation of a workspace.
type Task struct {
	// Placement is user-managed independently of runtime updates.
	Placement Placement `json:"placement,omitzero"`

	ID      string `json:"id"` // the runtime session id
	Title   string `json:"title"`
	BotID   string `json:"botId,omitempty"`   // set on remote snapshots from the host grant
	Source  string `json:"source,omitempty"`  // "" for the user, else the plugin that started it
	Runtime string `json:"runtime,omitempty"` // "" means "dsh"
	// Git actions pin a model for this conversation without changing defaults.
	GitAction     string `json:"gitAction,omitempty"`
	GitCredential string `json:"gitCredential,omitempty"`
	GitModel      string `json:"gitModel,omitempty"`
	// Worktree is the task's own git worktree; nil runs in the workspace.
	// A pending checkout must never fall back to the workspace.
	PendingWorktree *worktree.Draft `json:"pendingWorktree,omitempty"`
	Worktree        *worktree.Info  `json:"worktree,omitempty"`
	// Checkout is the id of the task Worktree was made for, when this one
	// took it over with the conversation (PublishChat); "" is ID.
	Checkout string `json:"checkout,omitempty"`
	// Terminal is set on a terminal session (ADR 0014): the user's own
	// claude, codex or login shell in a pseudo-terminal, listed with the
	// tasks but run by no executor. Its Runtime is RuntimeTerminal.
	Terminal *Terminal `json:"terminal,omitempty"`
	// RepoSession is the session repository's sessionId (ADR 0013 §1) a
	// task took over from the terminal session it was turned from (ADR
	// 0014 决定 6): the conversation stays one session there. "" lets the
	// ledger make one.
	RepoSession string `json:"repoSession,omitempty"`
	// HeldBy is the terminal session that holds the task's agent session
	// while the user works on it in the terminal (ADR 0011「在终端里接手」):
	// meanwhile nothing is sent to the task.
	HeldBy string `json:"heldBy,omitempty"`
	// Model is the model an Index task was started with; nil runs on the
	// one the settings choose.
	Model *ModelPick `json:"model,omitempty"`
	// AgentSession is the agent's own session a native executor's task
	// works on, once its runtime told it; a terminal session's is in
	// Terminal.
	AgentSession string `json:"agentSession,omitempty"`
	// Permission is the tier the task's executor runs at (ADR 0018): one of
	// permission.Tiers; "" is permission.Workspace, what tasks did before.
	Permission string `json:"permission,omitempty"`
	// HandedTo is the task another agent took this one over in (切换
	// Agent 继续): the task takes no more input, the new one goes on in
	// the same folder or worktree. HandedFrom is the other way round.
	HandedTo   string `json:"handedTo,omitempty"`
	HandedFrom string `json:"handedFrom,omitempty"`
	// ForkedFrom is the task whose conversation this one began with a copy
	// of (PublishChat); both go on.
	ForkedFrom string    `json:"forkedFrom,omitempty"`
	GTD        GTDStatus `json:"gtd,omitempty"`
	Pinned     bool      `json:"pinned,omitempty"`
	Unread     bool      `json:"unread,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`

	// Rebuilt is set on a task rewound or forked on an executor that could
	// not fork its agent's session: a new session, whose first message
	// carries the conversation before it (SaveSeed).
	Rebuilt bool `json:"rebuilt,omitempty"`
}

// ModelPick is a model of one of the user's credentials, and how hard it
// thinks ("": as the settings say for it).
type ModelPick struct {
	Credential string `json:"credential"`
	Model      string `json:"model"`
	Effort     string `json:"effort,omitempty"`
}

// RuntimeTerminal is the Runtime of a terminal session: no runtime runs it.
const RuntimeTerminal = "terminal"

// Terminal is what Alcove keeps of a terminal session (ADR 0014「任务面板」).
type Terminal struct {
	// Program is "claude", "codex" or "shell" (the login shell).
	Program string `json:"program"`
	// Shell is "cmd" for a login-shell session running Windows' cmd, which
	// joins commands its own way; "" for any other.
	Shell string `json:"shell,omitempty"`
	// AgentSession is the agent's own session id: the one Alcove gave
	// claude (--session-id), or the one codex reported; "" for a shell or
	// before codex reported it.
	AgentSession string `json:"agentSession,omitempty"`
	// RepoSession is the session repository's sessionId (ADR 0013 §1): a
	// UUID made when the session first started, kept across resumes.
	RepoSession string `json:"repoSession"`
	// Transcript is the agent's transcript file, once known.
	Transcript string `json:"transcript,omitempty"`
	// View is the view the session was last shown in: "conversation"
	// (the default) or "terminal".
	View string `json:"view,omitempty"`
	// Task is the structured task this session is linked to (ADR 0014
	// 决定 6): the one it was turned into (转成任务), or the one it opened
	// in the terminal (在终端里打开). Both share the agent's session and the
	// repository's sessionId; one of them holds it at a time.
	Task string `json:"task,omitempty"`
	// Exited is set once the program ended (or Alcove quit, hanging it
	// up); ExitCode is its code.
	Exited   bool      `json:"exited,omitempty"`
	ExitCode int       `json:"exitCode,omitempty"`
	EndedAt  time.Time `json:"endedAt,omitempty"`
}

// IsTerminal reports whether t is a terminal session.
func (t Task) IsTerminal() bool { return t.Terminal != nil }

// RuntimeKind returns the runtime kind this task runs on ("dsh" when unset).
func (t Task) RuntimeKind() string {
	if t.Runtime == "" {
		return "dsh"
	}
	return t.Runtime
}

type file struct {
	// Workspaces maps a workspace id to its tasks.
	Workspaces map[string][]Task `json:"workspaces"`
	// Migrated lists workspaces whose conversation from before tasks
	// existed ("main-<id>") was looked for.
	Migrated map[string]bool `json:"migrated,omitempty"`
}

// Store keeps tasks.json at Path, and each task's transcript (what the
// conversation view showed) under Dir/<workspace>/<task>.json.
type Store struct {
	Path string
	Dir  string
	mu   sync.Mutex
}

func (s *Store) transcript(ws, id string) string {
	p := filepath.Join(s.Dir, safe(ws), safe(id)+".json")
	if s.Dir != "" {
		s.migrateTranscript(ws, id, p)
	}
	return p
}

// migrateTranscript moves a transcript saved under its name from before
// upper-case letters were escaped to p, the first time p is used. It moves
// only a file whose directory entries carry exactly the old names: on a file
// system that ignores case, the old name of "A" also opens the transcript of
// task "a", which must stay where it is.
func (s *Store) migrateTranscript(ws, id, p string) {
	oldDir, oldName := legacySafe(ws), legacySafe(id)+".json"
	if oldDir == safe(ws) && oldName == filepath.Base(p) {
		return
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return
	}
	if !hasEntry(s.Dir, oldDir) || !hasEntry(filepath.Join(s.Dir, oldDir), oldName) {
		return
	}
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = os.Rename(filepath.Join(s.Dir, oldDir, oldName), p)
	}
}

// hasEntry reports whether dir has an entry named exactly name.
func hasEntry(dir, name string) bool {
	es, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range es {
		if e.Name() == name {
			return true
		}
	}
	return false
}

// safe makes an id one path element, distinct ids staying distinct even on
// a file system that ignores case (macOS, Windows): bytes other than
// lower-case letters, digits, '-' and '_' are written as %XX, whose hex
// digits are always upper case. A name that
// would grow long keeps its start and ends in "~" and a hash of the whole
// id ('~' is never written plain, so the two forms cannot meet).
func safe(id string) string { return escapeName(id, false) }

// legacySafe is safe as it was before upper-case letters were escaped; it is
// kept to find transcripts saved under those names.
func legacySafe(id string) string { return escapeName(id, true) }

func escapeName(id string, keepUpper bool) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || keepUpper && c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	if b.Len() <= maxName {
		return b.String()
	}
	sum := sha256.Sum256([]byte(id))
	return b.String()[:maxName/2] + "~" + hex.EncodeToString(sum[:16])
}

// maxName keeps transcript names (and their temporary files) well under
// file systems' 255-byte limit.
const maxName = 120

// SaveTranscript writes a task's transcript.
func (s *Store) SaveTranscript(ws, id string, v any) error {
	if s.Dir == "" {
		return nil
	}
	return fsutil.WriteJSON(s.transcript(ws, id), v, 0o600)
}

// LoadTranscript reads a task's transcript into v; a task without one
// leaves v alone and returns an error matching os.ErrNotExist.
func (s *Store) LoadTranscript(ws, id string, v any) error {
	if s.Dir == "" {
		return os.ErrNotExist
	}
	b, err := os.ReadFile(s.transcript(ws, id))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// TranscriptPath is where a task's transcript is kept.
func (s *Store) TranscriptPath(ws, id string) string { return s.transcript(ws, id) }

// LoadTranscriptAt is LoadTranscript that also says when the version read
// was saved (the file's time: a save replaces the whole file at once).
func (s *Store) LoadTranscriptAt(ws, id string, v any) (time.Time, error) {
	if s.Dir == "" {
		return time.Time{}, os.ErrNotExist
	}
	f, err := os.Open(s.transcript(ws, id))
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), json.Unmarshal(b, v)
}

// TranscriptTime is when a task's transcript was last saved; an error
// matching os.ErrNotExist when it has none.
func (s *Store) TranscriptTime(ws, id string) (time.Time, error) {
	if s.Dir == "" {
		return time.Time{}, os.ErrNotExist
	}
	fi, err := os.Stat(s.transcript(ws, id))
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

func (s *Store) load() (file, error) {
	var f file
	err := fsutil.ReadJSON(s.Path, &f)
	if f.Workspaces == nil {
		f.Workspaces = map[string][]Task{}
	}
	if f.Migrated == nil {
		f.Migrated = map[string]bool{}
	}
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

// Get returns task id in workspace ws, if persisted.
func (s *Store) Get(ws, id string) (Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return Task{}, false
	}
	for _, t := range f.Workspaces[ws] {
		if t.ID == id {
			return t, true
		}
	}
	return Task{}, false
}

// List returns a workspace's tasks, most recently updated first.
func (s *Store) List(ws string) ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	out := append([]Task(nil), f.Workspaces[ws]...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, err
}

// Put adds t to workspace ws, or replaces the task with the same id. A
// task's worktree is never dropped by a Put: a writer holding a copy taken
// before the worktree was recorded (the shell listing an agreed task while
// task.start creates its worktree) must not erase it. Remove forgets it.
func (s *Store) Put(ws string, t Task) error {
	return s.edit(func(f *file) {
		all := f.Workspaces[ws]
		for i := range all {
			if all[i].ID == t.ID {
				// Runtime updates can carry an older copy of the user’s GTD choice.
				t.GTD = all[i].GTD
				t.Placement = all[i].Placement
				if t.Worktree == nil {
					t.Worktree = all[i].Worktree
				}
				if t.Worktree != nil {
					t.PendingWorktree = nil
				} else if t.PendingWorktree == nil {
					t.PendingWorktree = all[i].PendingWorktree
				}
				all[i] = t
				return
			}
		}
		f.Workspaces[ws] = append(all, t)
	})
}

// Rename sets a task's title; an unknown task is left alone.
func (s *Store) Rename(ws, id, title string) error {
	return s.edit(func(f *file) {
		for i, t := range f.Workspaces[ws] {
			if t.ID == id {
				f.Workspaces[ws][i].Title = title
			}
		}
	})
}

// SetPinned pins or unpins a task at the top of its workspace's sidebar list.
func (s *Store) SetPinned(ws, id string, pinned bool) error {
	return s.edit(func(f *file) {
		for i, t := range f.Workspaces[ws] {
			if t.ID == id {
				f.Workspaces[ws][i].Pinned = pinned
			}
		}
	})
}

// SetUnread marks a task as unread or read in the sidebar.
func (s *Store) SetUnread(ws, id string, unread bool) error {
	return s.edit(func(f *file) {
		for i, t := range f.Workspaces[ws] {
			if t.ID == id {
				f.Workspaces[ws][i].Unread = unread
			}
		}
	})
}

// Touch moves a task to the top of its workspace's list.
func (s *Store) Touch(ws, id string, at time.Time) error {
	return s.edit(func(f *file) {
		for i, t := range f.Workspaces[ws] {
			if t.ID == id {
				f.Workspaces[ws][i].UpdatedAt = at
			}
		}
	})
}

// Remove forgets one task. The conversation stays with dsh.
func (s *Store) Remove(ws, id string) error {
	return s.edit(func(f *file) {
		detachChildren(f, Ref{ws, id})
		all := f.Workspaces[ws]
		for i := range all {
			if all[i].ID == id {
				f.Workspaces[ws] = append(all[:i], all[i+1:]...)
				break
			}
		}
		if s.Dir != "" {
			os.Remove(s.transcript(ws, id))
			os.Remove(s.composerPath(ws, id))
			s.dropChatFiles(ws, id)
		}
	})
}

// RemoveWorkspace forgets all of a workspace's tasks.
func (s *Store) RemoveWorkspace(ws string) error {
	return s.edit(func(f *file) {
		detachChildren(f, Ref{Workspace: ws})
		delete(f.Workspaces, ws)
		delete(f.Migrated, ws)
		if s.Dir != "" {
			os.RemoveAll(filepath.Join(s.Dir, safe(ws)))
			if old := legacySafe(ws); old != safe(ws) && hasEntry(s.Dir, old) {
				os.RemoveAll(filepath.Join(s.Dir, old))
			}
		}
	})
}

// Migrated reports whether the workspace's old conversation was looked for.
func (s *Store) Migrated(ws string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, _ := s.load()
	return f.Migrated[ws]
}

// Migrate records that the workspace's old conversation was looked for,
// adding it as a task when found is set.
func (s *Store) Migrate(ws string, found *Task) error {
	return s.edit(func(f *file) {
		if f.Migrated[ws] {
			return
		}
		f.Migrated[ws] = true
		if found != nil {
			f.Workspaces[ws] = append(f.Workspaces[ws], *found)
		}
	})
}
