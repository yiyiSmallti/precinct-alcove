package review

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Note is a comment on a passage of a document, at bytes Start to End of its
// text when it was last placed there.
type Note struct {
	ID    string `json:"id"`
	Quote string `json:"quote"`
	// Before is what stands before the passage, which tells two alike apart.
	Before string    `json:"before,omitempty"`
	Start  int       `json:"start"`
	End    int       `json:"end"`
	Line   int       `json:"line"` // from 1
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
	SentAt time.Time `json:"sentAt,omitzero"`
	Lost   bool      `json:"lost,omitempty"` // its passage is no longer there
}

// Sent reports whether the note went to an agent.
func (n Note) Sent() bool { return !n.SentAt.IsZero() }

// MaxNoteQuote is the longest passage a note is on.
const MaxNoteQuote = 4000

const noteBefore = 40

// NewNote makes a note on bytes start to end of text.
func NewNote(id, text string, start, end int, words string, at time.Time) Note {
	n := Note{ID: id, Quote: text[start:end], Text: strings.TrimSpace(words), At: at}
	return n.at(text, start)
}

func (n Note) at(text string, start int) Note {
	from := max(0, start-noteBefore)
	for from < start && !utf8.RuneStart(text[from]) {
		from++
	}
	n.Start, n.End, n.Before, n.Lost = start, start+len(n.Quote), text[from:start], false
	n.Line = 1 + strings.Count(text[:start], "\n")
	return n
}

// Place finds the note's passage in text as it is now: where it was, else the
// one like it whose surroundings agree most, nearest to where it was.
func (n Note) Place(text string) Note {
	if n.Quote == "" {
		n.Lost = true
		return n
	}
	best, score := -1, -1
	dist := 0
	for from := 0; from <= len(text); {
		i := strings.Index(text[from:], n.Quote)
		if i < 0 {
			break
		}
		at := from + i
		same := 0
		for same < len(n.Before) && same < at && n.Before[len(n.Before)-1-same] == text[at-1-same] {
			same++
		}
		away := max(at-n.Start, n.Start-at)
		if same > score || same == score && away < dist {
			best, score, dist = at, same, away
		}
		_, w := utf8.DecodeRuneInString(text[at:])
		from = at + w
	}
	if best < 0 {
		n.Lost = true
		return n
	}
	return n.at(text, best)
}

// Notes is the notes kept on a document, oldest first.
func (s Store) Notes(key string) ([]Note, error) {
	var out []Note
	err := fsutil.ReadJSON(s.path(key), &out)
	return out, err
}

// SaveNotes replaces the notes on a document.
func (s Store) SaveNotes(key string, ns []Note) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if len(ns) == 0 {
		if err := os.Remove(s.path(key)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return fsutil.WriteJSON(s.path(key), ns, 0o600)
}

// NotesMessage is what the unsent notes on file say to the agent, "" for
// none.
func NotesMessage(file string, ns []Note) string {
	var b strings.Builder
	fmt.Fprintf(&b, "我在文档 %s 里写了批注，请逐条处理：\n", file)
	n := 0
	for _, x := range ns {
		if x.Sent() {
			continue
		}
		n++
		where := fmt.Sprintf("%s:%d", file, x.Line)
		if more := strings.Count(strings.TrimSuffix(x.Quote, "\n"), "\n"); more > 0 {
			where += fmt.Sprintf("-%d", x.Line+more)
		}
		if x.Lost {
			where += "（原文已改动，下面是批注时的内容）"
		}
		fmt.Fprintf(&b, "\n%d. %s\n", n, where)
		lines := strings.Split(strings.TrimRight(x.Quote, "\n"), "\n")
		for i, l := range lines {
			if i == MaxQuoted {
				b.WriteString("> …\n")
				break
			}
			b.WriteString("> " + l + "\n")
		}
		b.WriteString("\n" + x.Text + "\n")
	}
	if n == 0 {
		return ""
	}
	return b.String()
}
