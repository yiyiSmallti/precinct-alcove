package shell

// 「即将插入」不能撤回：运行时收下就没办法再拿出来，所以「插入」前先说清楚
// 「插入后不能撤回」。(queue-friction-fixes 6)

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// steerTask opens one running Index task on its page.
func steerTask(t *testing.T, s *Shell, tt *ui.Tester, sid string) (*wsView, *taskView) {
	t.Helper()
	v := openWorkspace(s, "rt1")
	s.OnEvent("rt1", alrt.Event{Method: "session.event",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","event":{"type":"user/message","seq":1,"data":{"id":"u1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"初始任务"}]}}}`)})
	s.OnEvent("rt1", alrt.Event{Method: "session.status",
		Params: json.RawMessage(`{"sessionId":"` + sid + `","status":"running"}`)})
	s.mu.Lock()
	tk := v.tasks[sid]
	tk.meta.Runtime = alrt.KindIndex
	s.openTask(v, sid)
	s.mu.Unlock()
	tt.Frame()
	return v, tk
}

// TestInsertAsksFirst: 插入 on a queued message does not put it in at once: it
// says that a message put in cannot be taken back, and only 插入 there does.
func TestInsertAsksFirst(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v, tk := steerTask(t, s, tt, "chat-q")
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, text := range []string{"第一条排队", "第二条排队"} {
		tt.Type(text)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	s.mu.Lock()
	queued := len(tk.queued)
	s.mu.Unlock()
	if queued != 2 {
		t.Fatalf("queued %d messages, want 2", queued)
	}
	// The first 插入 asks first: the message stays queued and nothing is
	// put in yet.
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("插入后不能撤回") {
		t.Fatalf("插入 puts the message in without saying it cannot be taken back; texts: %v", tt.Texts())
	}
	s.mu.Lock()
	queued, steering := len(tk.queued), len(tk.steering)
	s.mu.Unlock()
	if queued != 2 || steering != 0 {
		t.Fatalf("the unanswered 插入 already moved it: queued %d, steering %d", queued, steering)
	}
	// 取消 leaves it queued.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	queued, confirming := len(tk.queued), tk.confirmInsert
	s.mu.Unlock()
	if queued != 2 || confirming != "" {
		t.Fatalf("取消 left queued %d and confirming %q", queued, confirming)
	}
	// 插入, then the 插入 the warning asks for, puts it in.
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("插入"); err != nil {
		t.Fatal(err)
	}
	// The confirmed 插入 hands the message over: it leaves the queue and the
	// send runs. With no workspace behind App here the send fails and puts it
	// back at the front of the queue, which is the end state to check: the
	// message is still there, and it did go out.
	until(t, tt, s, func() bool { return tk.err != "" })
	s.mu.Lock()
	queued, remaining, confirming := len(tk.queued), "", tk.confirmInsert
	if queued > 0 {
		remaining = tk.queued[0].text
	}
	s.mu.Unlock()
	if queued != 2 || remaining != "第一条排队" || confirming != "" {
		t.Fatalf("after the confirmed 插入: queued %d (%q), confirming %q", queued, remaining, confirming)
	}
	_ = v
}
