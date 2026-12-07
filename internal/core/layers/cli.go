// Package layers gives each session in a folder that is not a git
// repository its own writable LayerFS branch (a session layer), and merges
// what the session wrote back into the workspace folder at the end of each
// turn (Charter ADR 0015).
//
// Alcove calls the `layerfs` command the way it calls git: one process per
// call, one line of JSON back. It never links LayerFS's library.
package layers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// CLI runs the layerfs command against one LayerFS root (LAYERFS_ROOT).
type CLI struct {
	Bin  string // the layerfs command
	Root string // LAYERFS_ROOT: the home is Root/home
}

// Error is a refusal of the layerfs command: exit 125 with its JSON on
// stderr, exit 2 for a wrong command line (Code "Usage"), or a command that
// could not run at all (Code "Exec").
type Error struct {
	Code    string `json:"error"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
	// Fields are the refusal's other keys, flat beside the code (a
	// Conflict's commit and conflicts, a Dirty's changes).
	Fields map[string]json.RawMessage `json:"-"`
	Exit   int                        `json:"-"`
	Call   string                     `json:"-"`
}

func (e *Error) Error() string {
	s := fmt.Sprintf("layerfs %s: %s: %s", e.Call, e.Code, e.Message)
	if e.Fix != "" {
		s += " (fix: " + e.Fix + ")"
	}
	return s
}

// Field decodes one of the refusal's flat fields into v; false when absent.
func (e *Error) Field(name string, v any) bool {
	raw, ok := e.Fields[name]
	return ok && json.Unmarshal(raw, v) == nil
}

// Is lets errors.Is match a code: errors.Is(err, &Error{Code: "Conflict"}).
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code != "" && t.Code == e.Code
}

// The public refusal codes callers branch on.
var (
	ErrNotFound    = &Error{Code: "NotFound"}
	ErrExists      = &Error{Code: "Exists"}
	ErrConflict    = &Error{Code: "Conflict"}
	ErrUnavailable = &Error{Code: "Unavailable"}
	ErrBusy        = &Error{Code: "Busy"}
	ErrInUse       = &Error{Code: "InUse"}
	ErrDirty       = &Error{Code: "Dirty"}
	ErrCapacity    = &Error{Code: "Capacity"}
	ErrUnsupported = &Error{Code: "Unsupported"}
)

// Code is the refusal code of err, or "" when err is not a layerfs refusal.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Run calls `layerfs <args> --json` and decodes its answer into out (nil
// ignores it). A refusal is an *Error.
func (c *CLI) Run(ctx context.Context, out any, args ...string) error {
	_, err := c.RunRaw(ctx, out, args...)
	return err
}

// RunRaw is Run that also returns the answer's raw JSON.
func (c *CLI) RunRaw(ctx context.Context, out any, args ...string) (json.RawMessage, error) {
	call := strings.Join(args[:min(2, len(args))], " ")
	if c.Bin == "" {
		return nil, &Error{Code: "Exec", Message: "no layerfs command configured", Call: call}
	}
	cmd := exec.CommandContext(ctx, c.Bin, append(append([]string(nil), args...), "--json")...)
	cmd.Env = append(os.Environ(), "LAYERFS_ROOT="+c.Root, "LAYERFS_LOGS_TAG=alcove", "NO_COLOR=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return nil, &Error{Code: "Exec", Message: err.Error(), Call: call}
		}
		exit = ee.ExitCode()
	}
	switch exit {
	case 0:
		raw := bytes.TrimSpace(stdout.Bytes())
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return raw, &Error{Code: "BadAnswer", Message: fmt.Sprintf("%v: %s", err, raw), Call: call}
			}
		}
		return raw, nil
	case 125:
		return nil, parseRefusal(call, stderr.Bytes())
	case 2:
		return nil, &Error{Code: "Usage", Message: strings.TrimSpace(stderr.String()), Exit: 2, Call: call}
	default:
		return nil, &Error{Code: "Exec", Message: fmt.Sprintf("exit %d: %s", exit, strings.TrimSpace(stderr.String())), Exit: exit, Call: call}
	}
}

func parseRefusal(call string, stderr []byte) error {
	line := bytes.TrimSpace(stderr)
	// The refusal is the last JSON line (progress lines may come first).
	if i := bytes.LastIndexByte(line, '\n'); i >= 0 {
		line = line[i+1:]
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(line, &all); err != nil {
		return &Error{Code: "Failed", Message: string(bytes.TrimSpace(stderr)), Exit: 125, Call: call}
	}
	e := &Error{Exit: 125, Call: call, Fields: map[string]json.RawMessage{}}
	for k, v := range all {
		switch k {
		case "error":
			json.Unmarshal(v, &e.Code)
		case "message":
			json.Unmarshal(v, &e.Message)
		case "fix":
			json.Unmarshal(v, &e.Fix)
		default:
			e.Fields[k] = v
		}
	}
	return e
}

// ---------- the calls Alcove uses ----------

// Commit is a call's answer naming a Commit.
type Commit struct {
	Commit    string `json:"commit"`
	Unchanged bool   `json:"unchanged,omitempty"`
	Merged    bool   `json:"merged,omitempty"`
	FastFwd   bool   `json:"fast_forward,omitempty"`
}

// Conflict is one path a merge could not settle and why: content (the same
// lines changed on both sides), binary (a non-text file changed on both),
// delete (removed on one side, changed on the other) or another kind
// LayerFS names.
type Conflict struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// MergeConflicts reads the conflicts of a merge refused Conflict: with
// --detail the kinds, else the paths alone.
func MergeConflicts(err error) []Conflict {
	var e *Error
	if !errors.As(err, &e) || e.Code != "Conflict" {
		return nil
	}
	var detail struct {
		Conflicts []Conflict `json:"conflicts"`
	}
	if e.Field("detail", &detail) && len(detail.Conflicts) > 0 {
		return detail.Conflicts
	}
	var paths []string
	e.Field("conflicts", &paths)
	out := make([]Conflict, len(paths))
	for i, p := range paths {
		out[i] = Conflict{Path: p}
	}
	return out
}

// Change is one row of commit diff.
type Change struct {
	Path   string `json:"path"`
	Change string `json:"change"` // added, removed, modified
	Type   string `json:"type,omitempty"`
}

// Diff lists every path that differs between from and ref, all pages.
func (c *CLI) Diff(ctx context.Context, project, ref, from string) ([]Change, error) {
	var out []Change
	cursor := ""
	for {
		args := []string{"commit", "diff", project, ref, "--from", from, "--limit", "1000", "--detail"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		var page struct {
			Items      []Change `json:"items"`
			NextCursor string   `json:"next_cursor"`
		}
		if err := c.Run(ctx, &page, args...); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// Head is the head Commit of a branch.
func (c *CLI) Head(ctx context.Context, project, branch string) (string, error) {
	var b struct {
		Commit string `json:"commit"`
	}
	err := c.Run(ctx, &b, "branch", "get", project, branch)
	return b.Commit, err
}

// Mounted is the workspace status the session layer needs.
type Mounted struct {
	Changes     []Change `json:"changes"`
	BranchMoved bool     `json:"branch_moved"`
	State       string   `json:"state"`
}

// WorkspaceStatus is `workspace status`; NotFound when it is not mounted.
func (c *CLI) WorkspaceStatus(ctx context.Context, handle string) (Mounted, error) {
	var m Mounted
	err := c.Run(ctx, &m, "workspace", "status", handle)
	return m, err
}
