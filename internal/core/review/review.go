// Package review keeps the comments a user writes on a task's diff (ADR
// 0018 决定 4): lines of a file and what to do about them, gathered across
// files, then sent to the task's agent as one message.
package review

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// MaxQuoted is how many of the commented lines a message quotes.
const MaxQuoted = 20

// Comment is one comment on lines From–To of File (the changed file's own
// numbering; a removed line counts by the old file's).
type Comment struct {
	ID       string    `json:"id"`
	File     string    `json:"file"`
	From     int       `json:"from"`
	To       int       `json:"to"`
	Lines    []string  `json:"lines"`
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
	SentAt   time.Time `json:"sentAt,omitzero"`
	Resolved bool      `json:"-"` // set by Mark: its lines changed since it was sent (可能已处理)
}

// Sent reports whether the comment went to the agent.
func (c Comment) Sent() bool { return !c.SentAt.IsZero() }

// Store keeps each task's comments in <dir>/<key hash>.json.
type Store struct{ Dir string }

func (s Store) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.Dir, hex.EncodeToString(sum[:8])+".json")
}

// List is the task's comments, oldest first.
func (s Store) List(key string) ([]Comment, error) {
	var out []Comment
	err := fsutil.ReadJSON(s.path(key), &out)
	return out, err
}

// Save replaces the task's comments.
func (s Store) Save(key string, cs []Comment) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if len(cs) == 0 {
		err := os.Remove(s.path(key))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return fsutil.WriteJSON(s.path(key), cs, 0o600)
}

// Message is what the unsent comments say to the agent, one per comment:
// file:from-to, the lines (at most MaxQuoted), then the comment.
func Message(cs []Comment) string {
	var b strings.Builder
	b.WriteString("我在改动上留了评论，请逐条处理：\n")
	n := 0
	for _, c := range cs {
		if c.Sent() {
			continue
		}
		n++
		where := c.File + ":" + strconv.Itoa(c.From)
		if c.To != c.From {
			where += "-" + strconv.Itoa(c.To)
		}
		fmt.Fprintf(&b, "\n%d. %s\n```\n", n, where)
		lines := c.Lines
		if len(lines) > MaxQuoted {
			lines = lines[:MaxQuoted]
		}
		b.WriteString(strings.Join(lines, "\n"))
		fmt.Fprintf(&b, "\n```\n%s\n", strings.TrimSpace(c.Text))
	}
	if n == 0 {
		return ""
	}
	return b.String()
}

// Line is one line of a unified diff as shown: its text, and its number in
// the new file (0 for a removed line) and the old one (0 for an added one).
type Line struct {
	Text     string
	New, Old int
}

// Lines numbers a file's unified diff.
func Lines(diff string) []Line {
	var out []Line
	oldN, newN := 0, 0
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			// @@ -a,b +c,d @@
			var a, c int
			f := strings.Fields(l)
			if len(f) >= 3 {
				a, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(f[1], "-"), ",")[0])
				c, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(f[2], "+"), ",")[0])
			}
			oldN, newN = a, c
			out = append(out, Line{Text: l})
		case strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "---") || newN == 0 && oldN == 0:
			out = append(out, Line{Text: l})
		case strings.HasPrefix(l, "+"):
			out = append(out, Line{Text: l, New: newN})
			newN++
		case strings.HasPrefix(l, "-"):
			out = append(out, Line{Text: l, Old: oldN})
			oldN++
		default:
			out = append(out, Line{Text: l, New: newN, Old: oldN})
			newN++
			oldN++
		}
	}
	return out
}

// Number is the line's number a comment uses: the new file's, else the
// old one's; 0 for a header.
func (l Line) Number() int {
	if l.New > 0 {
		return l.New
	}
	return l.Old
}

// Mark sets Resolved on sent comments whose lines no longer read the same
// in the diff now (files: path → its unified diff).
func Mark(cs []Comment, files map[string]string) {
	for i := range cs {
		c := &cs[i]
		if !c.Sent() {
			continue
		}
		now := map[int]string{}
		for _, l := range Lines(files[c.File]) {
			if n := l.Number(); n >= c.From && n <= c.To {
				now[n] = l.Text
			}
		}
		same := len(now) == len(c.Lines)
		for k, text := range c.Lines {
			if now[c.From+k] != text {
				same = false
			}
		}
		c.Resolved = !same
	}
}
