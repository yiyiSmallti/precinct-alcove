package shell

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Only the rows in view are built: a match, or a message picked in the
// outline, far above them has to be scrolled to all the same.
func TestChatFindRowOutOfView(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	a.session.Entries = nil
	for i := range 80 {
		a.session.Entries = append(a.session.Entries,
			&events.Entry{Kind: events.User, Key: fmt.Sprintf("u%d", i), Text: fmt.Sprintf("第 %d 问", i)},
			&events.Entry{Kind: events.Assistant, Key: fmt.Sprintf("a%d", i), Text: fmt.Sprintf("第 %d 答", i)})
	}
	a.session.Entries[5].Text = "目标词在这里"
	s.mu.Unlock()
	frames := func() {
		for range 8 {
			tt.Frame()
		}
	}
	frames()
	if tt.HasText("第 2 问") || a.scroll.Y < 1000 {
		t.Fatalf("not at the end of a long conversation: %f", a.scroll.Y)
	}
	s.mu.Lock()
	a.chat.reader.openFind("目标词")
	s.mu.Unlock()
	frames()
	if !tt.HasText("1/1") || !tt.HasText("第 2 问") || a.chat.reader.reveal {
		t.Fatalf("match not shown: y=%f reveal=%v", a.scroll.Y, a.chat.reader.reveal)
	}
	s.mu.Lock()
	a.chat.reader.finding = false
	a.chat.reader.jump("u60")
	s.mu.Unlock()
	frames()
	if !tt.HasText("第 60 问") || a.chat.reader.reveal {
		t.Fatalf("outline did not jump: y=%f", a.scroll.Y)
	}
}

// In a split, ⌘F searches the conversation in front, not the first drawn.
func TestChatFindInFocusedSplit(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1400, 900)
	v, a, b := taskDrafts(t, s, tt)
	s.mu.Lock()
	s.deskStart(v, tabs.Right)
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.openTask(v, b.meta.ID)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Frame()
	if !b.chat.reader.finding || a.chat.reader.finding {
		t.Fatalf("front %v, other %v", b.chat.reader.finding, a.chat.reader.finding)
	}
}

// A native chat sends its files from the box, not as a terminal's.
func TestChatDraftACPFiles(t *testing.T) {
	s, tt := newShell(t)
	v, _, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := tasks.Task{ID: "acp-draft", Title: "原生", Terminal: &tasks.Terminal{Program: termsess.Claude, View: viewACP, Exited: true}}
	s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
	tk := s.addTask(v, meta)
	tk.input = "带附件"
	composerAttach[&tk.input] = []string{"/图.png"}
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
	s.mu.Lock()
	fresh := s.addTask(v, tk.meta)
	if fresh.input != "带附件" || !slices.Equal(composerAttach[&fresh.input], []string{"/图.png"}) || len(fresh.term.attach) != 0 {
		t.Fatalf("%q %v %v", fresh.input, composerAttach[&fresh.input], fresh.term.attach)
	}
}
