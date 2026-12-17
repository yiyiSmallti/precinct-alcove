package shell

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// armedIdle is a task whose idle period has run out: firing now compacts it.
func armedIdle(t *testing.T) (*Shell, *wsView, *taskView) {
	t.Helper()
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creds = []credentials.Credential{{ID: "model", Model: "test"}}
	s.chatTools.idle.Enabled = true
	a.session.Context = 220000
	a.session.Apply("session.event", json.RawMessage(`{"sessionId":"chat-a","event":{"type":"turn/end","seq":4,"data":{"reason":"completed"}}}`))
	a.session.Status = "idle"
	s.armIdleCompact(v, a)
	if a.chat.idle == nil {
		t.Fatal("did not arm")
	}
	a.chat.idle.since = s.nowT().Add(-54 * time.Minute)
	return s, v, a
}

// The refused start shows that the guards above it let the command through:
// without this, the tests below could pass because nothing ever fires.
func TestIdleCompactRefusedStart(t *testing.T) {
	s, v, a := armedIdle(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startErr = "模拟启动失败"
	s.fireIdleCompact(v, a, a.chat.idle)
	if !strings.Contains(a.err, "模拟启动失败") {
		t.Fatalf("did not try to compact: %q", a.err)
	}
	if a.chat.compacting || a.input != "" {
		t.Fatalf("compacting=%v input=%q", a.chat.compacting, a.input)
	}
}

func TestIdleCompactFailedSendClearsMark(t *testing.T) {
	s, _, a := armedIdle(t)
	a.chat.compacting = true
	s.compactSent(a)(nil)
	if !a.chat.compacting {
		t.Fatal("a running compaction clears the mark when its turn ends")
	}
	s.compactSent(a)(errors.New("未接收"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.chat.compacting {
		t.Fatal("still compacting")
	}
}

func TestIdleCompactLeavesDraftAlone(t *testing.T) {
	for name, block := range map[string]func(*Shell, *wsView, *taskView){
		"输入框": func(*Shell, *wsView, *taskView) {},
		"附件": func(_ *Shell, _ *wsView, a *taskView) {
			a.input = ""
			composerAttach[&a.input] = []string{"/图.png"}
		},
		"看板输入框": func(s *Shell, v *wsView, a *taskView) {
			a.input = ""
			*s.previewDraft("t:" + v.ws.ID + "/" + a.meta.ID) = "看板草稿"
		},
		"已移交":  func(_ *Shell, _ *wsView, a *taskView) { a.meta.HandedTo = "term" },
		"终端接手": func(_ *Shell, _ *wsView, a *taskView) { a.meta.HeldBy = "term" },
	} {
		t.Run(name, func(t *testing.T) {
			s, v, a := armedIdle(t)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.startErr = "不应执行到这里"
			a.input = "没发出的草稿"
			block(s, v, a)
			want := a.input
			s.fireIdleCompact(v, a, a.chat.idle)
			if a.input != want || a.err != "" || a.starting || a.chat.compacting {
				t.Fatalf("input=%q err=%q starting=%v compacting=%v", a.input, a.err, a.starting, a.chat.compacting)
			}
			delete(composerAttach, &a.input)
		})
	}
	// Handing over does not depend on the draft guard.
	for _, held := range []bool{true, false} {
		s, v, a := armedIdle(t)
		s.mu.Lock()
		if a.meta.HandedTo = "term"; held {
			a.meta.HandedTo, a.meta.HeldBy = "", "term"
		}
		s.fireIdleCompact(v, a, a.chat.idle)
		if a.input != "" || a.err != "" {
			t.Errorf("held=%v input=%q err=%q", held, a.input, a.err)
		}
		s.mu.Unlock()
	}
}

func TestIdleCompactStopsWithRemoval(t *testing.T) {
	for name, remove := range map[string]func(*Shell, *wsView, *taskView){
		"任务":     func(s *Shell, v *wsView, a *taskView) { s.removeTask(v, a) },
		"任务视图":   func(s *Shell, v *wsView, a *taskView) { s.removeTaskView(v, a) },
		"工作区":    func(s *Shell, v *wsView, _ *taskView) { s.removeWorkspaceUndoable(v) },
		"工作区已删除": func(s *Shell, v *wsView, _ *taskView) { s.hangUpWorkspace(v); delete(s.views, v.ws.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			s, v, a := armedIdle(t)
			s.mu.Lock()
			defer s.mu.Unlock()
			armed := a.chat.idle
			remove(s, v, a)
			if a.chat.idle != nil || armed.timer.Stop() {
				t.Fatal("timer outlived the removal")
			}
			// Even one already on its way to the UI thread does nothing.
			a.chat.idle = armed
			s.startErr = "不应执行到这里"
			s.fireIdleCompact(v, a, armed)
			if a.err != "" || a.starting {
				t.Fatalf("sent to a removed task: %q", a.err)
			}
			// And a turn ending out of sight does not arm another.
			s.armIdleCompact(v, a)
			if a.chat.idle != nil {
				t.Fatal("armed again")
			}
		})
	}
}

// Offsets found in folded text index the original: folding must keep the
// rune count, for İ (whose full lower case is two runes) as for the rest.
func TestChatFindFoldedOffsets(t *testing.T) {
	text := strings.Repeat("İ", 60) + "ẞKΣ\xff\xff\xff命中"
	hits := chatHits([]chatLine{{"a", text, false}}, "命中")
	if len(hits) != 1 || string([]rune(hits[0].text)[hits[0].offset:]) != "命中" {
		t.Fatalf("%+v", hits)
	}
	if got := indexLines([]chatLine{{"a", text, false}}, nil).match("命中"); !strings.HasSuffix(got, "命中") {
		t.Fatalf("snippet %q", got)
	}
	if at := runeByte(text, hits[0].offset); text[at:] != "命中" || runeByte(text, 1000) != len(text) {
		t.Fatalf("byte offset %d of %d", at, len(text))
	}
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	r := ev{sid: a.meta.ID, seq: 1}
	r.say(s, 1, 1, "占位")
	s.mu.Lock()
	a.session.Entries[len(a.session.Entries)-1].Text = text
	a.chat.reader.openFind("命中")
	s.mu.Unlock()
	for range 4 {
		tt.Frame()
	}
	if !tt.HasText("1/1") {
		t.Fatal(tt.Texts())
	}
}
