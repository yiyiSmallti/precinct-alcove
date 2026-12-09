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
	"slices"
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
	SessionID string `json:"sessionId"`
	Workspace string `json:"workspace"`
	Task      string `json:"task"`
	// Earlier are the task ids the conversation had before Task, oldest
	// first: a terminal session and the task it was turned into.
	Earlier   []string   `json:"earlier,omitempty"`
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
	// SessionID, when set, is the repository id a conversation seen the
	// first time takes: the one it carries over from the terminal session
	// it was turned from (ADR 0013 §1, ADR 0014 决定 6).
	SessionID                     string
	Runtime, Source, Title, Model string
	Worktree, Branch, Base        string
	Tokens                        int
}

// Store is the ledger of every organization workspace.
type Store struct {
	Dir string
	// Secrets, when set, lists the values Alcove knows to be secret; they
	// are replaced by «secret:Name» before an event reaches the disk, so the
	// ledger never holds one, whether or not the runtime that knew it still
	// runs when the ledger is read.
	Secrets func() []Secret
	mu      sync.Mutex
	// checked lists the ledgers whose tail was reconciled with the index
	// since the process started.
	checked map[string]bool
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
		id := m.SessionID
		if id == "" {
			id = newID()
		}
		r = &Record{SessionID: id, Workspace: ws, Task: task, Status: StatusRunning, StartedAt: now, UpdatedAt: now}
		// The same repository session under another task id before (a
		// terminal session turned into this task, or back): it goes on
		// from there, its seq continuing, instead of a second record.
		for k, o := range idx.Sessions {
			if m.SessionID != "" && o.SessionID == m.SessionID {
				r = o
				delete(idx.Sessions, k)
				if !slices.Contains(r.Earlier, k) {
					r.Earlier = append(r.Earlier, k)
				}
				r.Task, r.Status, r.EndedAt, r.UpdatedAt = task, StatusRunning, nil, now
				// The entries of this task's view count from its own start.
				r.Hashes, r.EntrySeq = nil, nil
				break
			}
		}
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

// entryMark keeps the entry checkpoint beside the event that commits it.
type entryMark struct {
	Task  string `json:"task"`
	Index int    `json:"index"`
	Hash  string `json:"hash"`
}

type logHeader struct {
	Seq  int        `json:"seq"`
	Ref  *int       `json:"ref"`
	Mark *entryMark `json:"_entry"`
}

// prepareAppend reserves the session ID before its first event can reach disk.
func (s *Store) prepareAppend(ws, task string, m Meta, now time.Time) (*index, *Record, error) {
	idx, err := s.load(ws)
	if err != nil {
		return nil, nil, err
	}
	reserve := idx.Sessions[task] == nil
	r := s.ensure(idx, ws, task, m, now)
	if reserve {
		if err := s.save(ws, idx); err != nil {
			return nil, nil, err
		}
	}
	if err := s.reconcile(ws, r); err != nil {
		return nil, nil, err
	}
	return idx, r, nil
}

// commitAppend invalidates reconciliation if any part of the write fails.
// The file may already contain complete events that are absent from the index.
func (s *Store) commitAppend(ws string, idx *index, r *Record, lines []map[string]any, now time.Time) error {
	err := s.appendLines(ws, r.SessionID, lines, now)
	if err == nil {
		err = s.save(ws, idx)
	}
	if err != nil {
		delete(s.checked, ws+"\x00"+r.SessionID)
	}
	return err
}

// AppendEntries exports the transcript entries of task starting at entry
// index base: new ones become events, ones already exported that changed
// become revise events. It returns the record and how many events it added.
func (s *Store) AppendEntries(ws, task string, base int, entries []events.Entry, m Meta, status string) (Record, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	idx, r, err := s.prepareAppend(ws, task, m, now)
	if err != nil {
		return Record{}, 0, err
	}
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
		lines[len(lines)-1]["_entry"] = entryMark{Task: task, Index: at, Hash: h}
	}
	if status != "" && r.Status != StatusDone {
		// An ended conversation stays ended: a later flush of its view
		// (the runtime exiting) only adds what was left.
		r.Status = status
	}
	r.UpdatedAt = now
	if err := s.commitAppend(ws, idx, r, lines, now); err != nil {
		return Record{}, 0, err
	}
	return *r, len(lines), nil
}

// AppendEvent adds one event (approval, artifact) to task's ledger.
func (s *Store) AppendEvent(ws, task string, ev map[string]any, m Meta) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	idx, r, err := s.prepareAppend(ws, task, m, now)
	if err != nil {
		return Record{}, err
	}
	r.Seq++
	ev["seq"] = r.Seq
	r.UpdatedAt = now
	if err := s.commitAppend(ws, idx, r, []map[string]any{ev}, now); err != nil {
		return Record{}, err
	}
	return *r, nil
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
	if r := idx.bySessionID(sessionID); r != nil {
		return *r, true
	}
	return Record{}, false
}

func (idx *index) bySessionID(sessionID string) *Record {
	for _, r := range idx.Sessions {
		if r.SessionID == sessionID {
			return r
		}
	}
	return nil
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
	return s.read(ws, sessionID, from, limit, maxBytes, -1)
}

// ReadPage returns the manifest and an event page from the same committed
// index snapshot. A log tail whose index write failed is not yet visible.
func (s *Store) ReadPage(ws, sessionID string, from, limit, maxBytes int) (Record, bool, []json.RawMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.load(ws)
	if err != nil {
		return Record{}, false, nil, false, err
	}
	r := idx.bySessionID(sessionID)
	if r == nil {
		return Record{}, false, nil, false, nil
	}
	page, more, err := s.read(ws, sessionID, from, limit, maxBytes, r.Seq)
	return *r, true, page, more, err
}

func (s *Store) read(ws, sessionID string, from, limit, maxBytes, lastSeq int) ([]json.RawMessage, bool, error) {
	if lastSeq >= 0 && from > lastSeq {
		return nil, false, nil
	}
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
		var head logHeader
		if json.Unmarshal(line, &head) != nil || head.Seq < from {
			continue
		}
		if lastSeq >= 0 && head.Seq > lastSeq {
			break
		}
		if head.Mark != nil {
			var event map[string]json.RawMessage
			if err := json.Unmarshal(line, &event); err != nil {
				return nil, false, err
			}
			delete(event, "_entry")
			line, err = json.Marshal(event)
			if err != nil {
				return nil, false, err
			}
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
	for k := range s.checked {
		if strings.HasPrefix(k, ws+"\x00") {
			delete(s.checked, k)
		}
	}
	return os.RemoveAll(s.wsDir(ws))
}

// reconcile makes r's seq follow its ledger once per process: the ledger
// is written before the index, so a crash between the two leaves events the
// index does not count. Their seqs are taken over (never handed out twice);
// a torn last line is cut off. New events carry the entry checkpoints
// needed to make retries idempotent, including revisions.
func (s *Store) reconcile(ws string, r *Record) error {
	key := ws + "\x00" + r.SessionID
	if s.checked[key] {
		return nil
	}
	path := filepath.Join(s.wsDir(ws), safe(r.SessionID)+".jsonl")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = nil, nil
	}
	if err != nil {
		return err
	}
	last, good := 0, 0
	for off := 0; off < len(b); {
		nl := bytes.IndexByte(b[off:], '\n')
		if nl < 0 {
			break // no newline: a torn write
		}
		var head logHeader
		if json.Unmarshal(b[off:off+nl], &head) == nil {
			last = max(last, head.Seq)
			if mark := head.Mark; head.Seq > r.Seq && mark != nil && mark.Task == r.Task && mark.Index >= 0 {
				for len(r.Hashes) <= mark.Index {
					r.Hashes, r.EntrySeq = append(r.Hashes, ""), append(r.EntrySeq, 0)
				}
				r.Hashes[mark.Index] = mark.Hash
				r.EntrySeq[mark.Index] = head.Seq
				if head.Ref != nil {
					r.EntrySeq[mark.Index] = *head.Ref
				}
			}
		}
		// A whole line that does not parse is kept (Read skips it); only
		// what follows the last newline is a torn write.
		off = off + nl + 1
		good = off
	}
	if good < len(b) {
		if err := os.Truncate(path, int64(good)); err != nil {
			return err
		}
	}
	if last > r.Seq {
		r.Seq = last
	}
	if s.checked == nil {
		s.checked = map[string]bool{}
	}
	s.checked[key] = true
	return nil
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
		buf.Write(s.mask(b))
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

// mask replaces the known secrets in one marshalled event (as they appear
// JSON-encoded) by their markers.
func (s *Store) mask(line []byte) []byte {
	if s.Secrets == nil {
		return line
	}
	var secs []Secret
	for _, sec := range s.Secrets() {
		if len(sec.Value) >= minSecret {
			secs = append(secs, sec)
		}
	}
	if len(secs) == 0 {
		return line
	}
	sort.SliceStable(secs, func(i, j int) bool { return len(secs[i].Value) > len(secs[j].Value) })
	// Replace in the decoded strings, then encode again: replacing in the
	// encoded line could cut an escape sequence in two.
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return line
	}
	changed := false
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			for _, sec := range secs {
				if strings.Contains(t, sec.Value) {
					t, changed = strings.ReplaceAll(t, sec.Value, "«secret:"+sec.Name+"»"), true
				}
			}
			return t
		case map[string]any:
			for k, e := range t {
				t[k] = walk(e)
			}
		case []any:
			for i, e := range t {
				t[i] = walk(e)
			}
		}
		return x
	}
	v = walk(v)
	if !changed {
		return line
	}
	out, err := json.Marshal(v)
	if err != nil {
		return line
	}
	return out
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
