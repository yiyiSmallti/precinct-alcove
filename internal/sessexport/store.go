// Package sessexport keeps what the session repository (Charter ADR 0013)
// uploads from an organization workspace: per conversation a ledger of
// events with stable, gap-free sequence numbers, built from the finished
// entries of the conversation view at each turn end, the approvals of that
// conversation and the artifacts (diff) it produced. The ledger is the
// queue: the plugin that uploads it keeps only a cursor. Nothing here is
// masked; Redact masks a page when the plugin reads it.
//
// Layout: Dir/<workspace>/index.json lists the conversations by task id;
// Dir/<workspace>/<session id>.jsonl holds each one's events. Files are
// 0600, like the transcripts they are derived from.
package sessexport

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Session statuses.
const (
	StatusRunning = "running"
	StatusIdle    = "idle"
	StatusDone    = "done"
)

// Record is one conversation of an organization workspace as the
// repository knows it. SessionID is the repository's own id, made when the
// conversation is first seen; Task is the Alcove task (runtime session)
// id, kept as a link.
type Record struct {
	SessionID string     `json:"sessionId"`
	Workspace string     `json:"workspace"`
	Task      string     `json:"task"`
	Runtime   string     `json:"runtime,omitempty"`
	Source    string     `json:"source,omitempty"`
	Title     string     `json:"title,omitempty"`
	Model     string     `json:"model,omitempty"`
	Worktree  string     `json:"worktree,omitempty"`
	Branch    string     `json:"branch,omitempty"`
	Base      string     `json:"base,omitempty"`
	Seq       int        `json:"seq"`
	Status    string     `json:"status"`
	StartedAt time.Time  `json:"startedAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Tokens    int        `json:"tokens,omitempty"`
	// Hashes and EntrySeq follow the transcript entries exported so far,
	// by entry index: what each looked like and which seq carried it, so a
	// changed entry becomes a revise event instead of a second copy.
	Hashes   []string `json:"hashes,omitempty"`
	EntrySeq []int    `json:"entrySeq,omitempty"`
}

// Meta is what the caller knows about a conversation when it exports.
type Meta struct {
	Runtime, Source, Title, Model string
	Worktree, Branch, Base        string
	Tokens                        int
}

// Store is the ledger of every organization workspace.
type Store struct {
	Dir string
	mu  sync.Mutex
}

type index struct {
	Sessions map[string]*Record `json:"sessions"` // by task id
}

func (s *Store) wsDir(ws string) string { return filepath.Join(s.Dir, safe(ws)) }

func (s *Store) load(ws string) (*index, error) {
	idx := &index{Sessions: map[string]*Record{}}
	b, err := os.ReadFile(filepath.Join(s.wsDir(ws), "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return idx, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, idx); err != nil {
		return nil, fmt.Errorf("session export index of %s: %w", ws, err)
	}
	if idx.Sessions == nil {
		idx.Sessions = map[string]*Record{}
	}
	return idx, nil
}

func (s *Store) save(ws string, idx *index) error {
	if err := os.MkdirAll(s.wsDir(ws), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(filepath.Join(s.wsDir(ws), "index.json"), idx, 0o600)
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (s *Store) ensure(idx *index, ws, task string, m Meta, now time.Time) *Record {
	r := idx.Sessions[task]
	if r == nil {
		r = &Record{SessionID: newID(), Workspace: ws, Task: task, Status: StatusRunning, StartedAt: now, UpdatedAt: now}
		idx.Sessions[task] = r
	}
	if m.Runtime != "" {
		r.Runtime = m.Runtime
	}
	if m.Source != "" {
		r.Source = m.Source
	}
	if m.Title != "" {
		r.Title = m.Title
	}
	if m.Model != "" {
		r.Model = m.Model
	}
	if m.Worktree != "" {
		r.Worktree, r.Branch, r.Base = m.Worktree, m.Branch, m.Base
	}
	if m.Tokens > 0 {
		r.Tokens = m.Tokens
	}
	return r
}

// Exported reports how many transcript entries of task were exported.
func (s *Store) Exported(ws, task string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil || idx.Sessions[task] == nil {
		return 0
	}
	return len(idx.Sessions[task].Hashes)
}

// AppendEntries exports the transcript entries of task starting at entry
// index base: new ones become events, ones already exported that changed
// become revise events. It returns the record and how many events it added.
func (s *Store) AppendEntries(ws, task string, base int, entries []events.Entry, m Meta, status string) (Record, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, 0, err
	}
	now := time.Now().UTC()
	r := s.ensure(idx, ws, task, m, now)
	var lines []map[string]any
	for i, e := range entries {
		at := base + i
		h := entryHash(e)
		ev := FromEntry(e)
		switch {
		case at < len(r.Hashes) && r.Hashes[at] == h:
			continue
		case at < len(r.Hashes):
			r.Seq++
			lines = append(lines, map[string]any{"seq": r.Seq, "type": "revise", "ref": r.EntrySeq[at], "entry": ev})
			r.Hashes[at] = h
		default:
			for len(r.Hashes) < at {
				// A gap (entries the view never saw again): keep indexes aligned.
				r.Hashes, r.EntrySeq = append(r.Hashes, ""), append(r.EntrySeq, 0)
			}
			r.Seq++
			ev["seq"] = r.Seq
			lines = append(lines, ev)
			r.Hashes, r.EntrySeq = append(r.Hashes, h), append(r.EntrySeq, r.Seq)
		}
	}
	if status != "" {
		r.Status = status
	}
	r.UpdatedAt = now
	if err := s.appendLines(ws, r.SessionID, lines, now); err != nil {
		return Record{}, 0, err
	}
	return *r, len(lines), s.save(ws, idx)
}

// AppendEvent adds one event (approval, artifact) to task's ledger.
func (s *Store) AppendEvent(ws, task string, ev map[string]any, m Meta) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, err
	}
	now := time.Now().UTC()
	r := s.ensure(idx, ws, task, m, now)
	r.Seq++
	ev["seq"] = r.Seq
	r.UpdatedAt = now
	if err := s.appendLines(ws, r.SessionID, []map[string]any{ev}, now); err != nil {
		return Record{}, err
	}
	return *r, s.save(ws, idx)
}

// Ensure returns task's record, making it (and its repository id) the
// first time.
func (s *Store) Ensure(ws, task string, m Meta) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, err
	}
	_, had := idx.Sessions[task]
	r := s.ensure(idx, ws, task, m, time.Now().UTC())
	if had {
		return *r, nil
	}
	return *r, s.save(ws, idx)
}

// End marks task's conversation over.
func (s *Store) End(ws, task, status string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, false, err
	}
	r := idx.Sessions[task]
	if r == nil {
		return Record{}, false, nil
	}
	now := time.Now().UTC()
	r.Status, r.EndedAt, r.UpdatedAt = status, &now, now
	return *r, true, s.save(ws, idx)
}

// Lookup finds the record of a task (by task id) or of a repository
// session id.
func (s *Store) Lookup(ws, task, sessionID string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, false
	}
	if task != "" {
		if r := idx.Sessions[task]; r != nil {
			return *r, true
		}
		return Record{}, false
	}
	for _, r := range idx.Sessions {
		if r.SessionID == sessionID {
			return *r, true
		}
	}
	return Record{}, false
}

// List returns a workspace's conversations, those updated at or after
// since (zero for all), oldest first.
func (s *Store) List(ws string, since time.Time) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, r := range idx.Sessions {
		if since.IsZero() || !r.UpdatedAt.Before(since) {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

// Read returns the raw events with seq >= from, at most limit of them and
// about maxBytes (always at least one), and whether more follow.
func (s *Store) Read(ws, sessionID string, from, limit, maxBytes int) ([]json.RawMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(filepath.Join(s.wsDir(ws), safe(sessionID)+".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var out []json.RawMessage
	size := 0
	for sc.Scan() {
		line := sc.Bytes()
		var head struct {
			Seq int `json:"seq"`
		}
		if json.Unmarshal(line, &head) != nil || head.Seq < from {
			continue
		}
		if len(out) >= limit || (len(out) > 0 && size+len(line) > maxBytes) {
			return out, true, nil
		}
		out = append(out, append(json.RawMessage(nil), line...))
		size += len(line)
	}
	return out, false, sc.Err()
}

// Remove drops a workspace's ledger (the workspace left the organization
// or was deleted: organization data does not stay on the device).
func (s *Store) Remove(ws string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.RemoveAll(s.wsDir(ws))
}

func (s *Store) appendLines(ws, sessionID string, lines []map[string]any, now time.Time) error {
	if len(lines) == 0 {
		return nil
	}
	if err := os.MkdirAll(s.wsDir(ws), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, l := range lines {
		if _, ok := l["at"]; !ok {
			l["at"] = now.Format(time.RFC3339Nano)
		}
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(filepath.Join(s.wsDir(ws), safe(sessionID)+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func entryHash(e events.Entry) string {
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// FromEntry is the repository event of one conversation entry.
func FromEntry(e events.Entry) map[string]any {
	switch e.Kind {
	case events.User, events.Assistant:
		return map[string]any{"type": "message", "role": string(e.Kind), "text": e.Text}
	case events.Reasoning:
		return map[string]any{"type": "reasoning", "text": e.Text}
	case events.Compaction:
		ev := map[string]any{"type": "compaction", "text": e.Text}
		if e.IsError {
			ev["isError"], ev["result"] = true, e.Result
		}
		return ev
	case events.Tool:
		if e.Agent != "" || e.AgentStatus != "" {
			return map[string]any{"type": "subagent", "tool": e.ToolName, "args": e.Args, "agent": e.Agent,
				"status": e.AgentStatus, "steps": e.AgentSteps, "answer": e.AgentResult, "result": e.Result}
		}
		return map[string]any{"type": "tool", "tool": e.ToolName, "args": e.Args, "result": e.Result, "isError": e.IsError}
	}
	return map[string]any{"type": "notice", "text": e.Text}
}

// safe makes an id one path element.
func safe(id string) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
