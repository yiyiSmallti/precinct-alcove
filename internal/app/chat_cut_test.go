package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// The cut falls right before a message of the user's, whatever the turn
// before it looks like: stopped, steered, or cut short by a crash.
func TestChatCuts(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	src := tasks.Task{ID: "chat-cuts", Runtime: "index"}
	session := events.NewSession(src.ID)
	seq := 0
	var lines []string
	send := func(kind, data string, logged bool) {
		seq++
		line := fmt.Sprintf(`{"type":%q,"seq":%d,"data":%s}`, kind, seq, data)
		if logged {
			lines = append(lines, line)
		}
		session.Apply("session.event", []byte(fmt.Sprintf(`{"sessionId":%q,"event":%s}`, src.ID, line)))
	}
	user := func(id, text string) {
		send("user/message", fmt.Sprintf(`{"id":%q,"source":{"kind":"user"},"content":[{"type":"text","text":%q}]}`, id, text), true)
	}
	reply := func(turn int, text string) {
		send("assistant/message", fmt.Sprintf(`{"turn":%d,"message":{"content":[{"type":"text","text":%q}]}}`, turn, text), true)
	}
	user("m1", "one")
	// Streamed, then stopped: on the page, never in the log.
	send("assistant/live-chunk", `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"half"}}`, false)
	send("turn/end", `{"reason":{"kind":"aborted","by":"user"}}`, true)
	user("m2", "two")
	reply(2, "before steering")
	user("m3", "steered")
	reply(2, "after steering") // and the app was killed: no turn/end
	lines = append(lines, `{"type":"assistant/mess`)
	user("m4", "four")
	reply(3, "last")
	send("turn/end", `{"reason":{"kind":"completed"}}`, true)

	path := a.chatLog(src.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	snap := session.Snapshot()
	at := func(text string) int {
		for i, e := range snap.Entries {
			if e.Text == text {
				return i
			}
		}
		t.Fatalf("no row %q in %+v", text, snap.Entries)
		return -1
	}
	upTo := func(id string) string {
		var b strings.Builder
		for _, l := range lines {
			if id != "" && strings.Contains(l, `"id":"`+id+`"`) {
				break
			}
			b.WriteString(l + "\n")
		}
		return b.String()
	}
	for _, c := range []struct{ row, before string }{
		{"one", "m1"}, {"two", "m2"}, {"steered", "m3"}, {"four", "m4"}, // rewind
		{"half", "m2"}, {"before steering", "m3"}, {"after steering", "m4"}, {"last", ""}, // fork
	} {
		p, err := a.PlanChat("ws", src, snap, at(c.row))
		if err != nil {
			t.Fatalf("%s: %v", c.row, err)
		}
		if string(p.prefix) != upTo(c.before) {
			t.Fatalf("%s: cut at\n%s", c.row, p.prefix)
		}
		if p.Rewind && p.MessageID != c.before {
			t.Fatalf("%s: message %s", c.row, p.MessageID)
		}
		want := len(snap.Entries)
		if c.before != "" {
			want = at(map[string]string{"m1": "one", "m2": "two", "m3": "steered", "m4": "four"}[c.before])
		}
		if len(p.snapshot.Entries) != want {
			t.Fatalf("%s: %d rows, want %d", c.row, len(p.snapshot.Entries), want)
		}
	}

	// A message sent since the page was read: a fork stops short of it, a
	// rewind starts over.
	last := at("last")
	full := upTo("")
	user("m5", "five")
	if err := os.WriteFile(path, []byte(upTo("")), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := a.PlanChat("ws", src, snap, last); err != nil || string(p.prefix) != full {
		t.Fatal("fork of an earlier reply", err)
	}
	if _, err := a.PlanChat("ws", src, snap, at("four")); !errors.Is(err, errChatChanged) {
		t.Fatal("rewound over a message not shown", err)
	}
}
