package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/redact"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A terminal session's directory (<数据目录>/terminals/<id>/) holds what
// Alcove keeps of it beside its task record:
//
//   - settings.json: claude's hook settings (--settings);
//   - history.vt: the terminal's scrollback when it ended, shown again
//     after a restart (ADR 0014 决定 8);
//   - conversation.json: the conversation's entries (events.Snapshot), the
//     uniform format ADR 0013 uploads, with its seq;
//   - manifest.json: the session repository's fields (Manifest);
//   - decisions.jsonl: the permission requests and how they were answered
//     (Decision), ADR 0013 §3「审批记录」.
const (
	SettingsName     = "settings.json"
	HistoryName      = "history.vt"
	ConversationName = "conversation.json"
	ManifestName     = "manifest.json"
	DecisionsName    = "decisions.jsonl"
	AgyLogName       = "agy.log"
)

// Manifest is the host's part of a terminal session's manifest in the
// session repository (ADR 0013 §2, the session_export contract): the
// repository's session id (not Alcove's task id), the workspace, the task,
// the agent's session ids it went through, the program as its runtime, and
// when it started and ended. Device, transcript, unreadable and exitCode
// are a terminal session's own.
type Manifest struct {
	ID            string    `json:"id"`
	Workspace     string    `json:"workspace"`
	Tasks         []string  `json:"tasks"`
	AgentSessions []string  `json:"agentSessions,omitempty"`
	Kind          string    `json:"kind"`     // "terminal"
	Runtime       string    `json:"runtime"`  // claude | codex | shell
	Executor      string    `json:"executor"` // "local": the user's own program
	Mode          string    `json:"mode"`     // "native"
	Title         string    `json:"title,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
	EndedAt       time.Time `json:"endedAt,omitempty"`
	Status        string    `json:"status"` // running | ended
	Device        string    `json:"device,omitempty"`
	Transcript    string    `json:"transcript,omitempty"`
	Unreadable    bool      `json:"unreadable,omitempty"`
	ExitCode      *int      `json:"exitCode,omitempty"`
}

// Decision is one line of decisions.jsonl: the row format of a task's
// decisions with workspaceId and the repository's sessionId, and where it
// was answered (ADR 0013 §3).
type Decision struct {
	Time        time.Time       `json:"time"`
	WorkspaceID string          `json:"workspaceId"`
	SessionID   string          `json:"sessionId"`
	RequestID   string          `json:"requestId"`
	Tool        string          `json:"tool"`
	Input       json.RawMessage `json:"input,omitempty"`
	// Outcome is allow, deny or unknown (answered in the terminal, and the
	// transcript does not tell).
	Outcome    string `json:"outcome"`
	AnsweredIn string `json:"answeredIn"` // alcove | terminal
	Device     string `json:"device,omitempty"`
}

// Records writes a session directory's records. Writes are serialized.
type Records struct {
	Dir string
	// Redact masks project secret values in every record before it is
	// written.
	Redact func(string) string
	mu     sync.Mutex
}

// Decide appends a decision.
func (r *Records) Decide(d Decision) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d.Time.IsZero() {
		d.Time = time.Now().UTC()
	}
	if r.Redact != nil && len(d.Input) > 0 {
		// Input is the tool's own arguments, not this record's schema:
		// every field in it (including key, type, mode, tool, ...) may
		// hold a project secret and must be masked.
		d.Input = redact.BytesAll(d.Input, r.Redact)
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if r.Redact != nil {
		b = redact.Bytes(b, r.Redact)
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(r.Dir, DecisionsName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Decisions reads decisions.jsonl.
func Decisions(dir string) ([]Decision, error) {
	b, err := os.ReadFile(filepath.Join(dir, DecisionsName))
	if err != nil {
		return nil, err
	}
	var out []Decision
	for _, l := range splitLines(b) {
		var d Decision
		if json.Unmarshal(l, &d) == nil {
			out = append(out, d)
		}
	}
	return out, nil
}

// SaveManifest writes manifest.json.
func (r *Records) SaveManifest(m Manifest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.Kind == "" {
		m.Kind = "terminal"
	}
	if m.Executor == "" {
		m.Executor, m.Mode = "local", "native"
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if r.Redact != nil {
		b = redact.Bytes(b, r.Redact)
	}
	return fsutil.WriteFile(filepath.Join(r.Dir, ManifestName), append(b, '\n'), 0o600)
}

// SaveConversation writes conversation.json: the entries and seq, the
// number of entries the session has had (entries only grow).
func (r *Records) SaveConversation(snap events.Snapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if r.Redact != nil {
		b = redact.Bytes(b, r.Redact)
	}
	return fsutil.WriteFile(filepath.Join(r.Dir, ConversationName), append(b, '\n'), 0o600)
}

// SaveHistory writes the terminal's scrollback.
func (r *Records) SaveHistory(vt []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(vt) == 0 {
		return nil
	}
	if r.Redact != nil {
		vt = []byte(r.Redact(string(vt)))
	}
	if len(vt) == 0 {
		return nil
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.Dir, HistoryName), vt, 0o600)
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		i := 0
		for i < len(b) && b[i] != '\n' {
			i++
		}
		if i > 0 {
			out = append(out, b[:i])
		}
		if i == len(b) {
			break
		}
		b = b[i+1:]
	}
	return out
}
