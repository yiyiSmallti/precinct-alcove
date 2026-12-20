package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestChatBranchActions(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	dir := t.TempDir()
	v.ws.Dir = dir
	const id = "chat-example"
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: id, Title: "原任务", Runtime: "index"})
	s.openTask(v, id)
	s.mu.Unlock()
	var log strings.Builder
	add := func(line string) {
		log.WriteString(line + "\n")
		tk.session.Apply("session.event", []byte(fmt.Sprintf(`{"sessionId":%q,"event":%s}`, id, line)))
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "file")
	write(file, "before")
	if !s.App.CaptureChatFiles(dir, "first") {
		t.Fatal("capture")
	}
	write(file, "after")
	attached := filepath.Join(t.TempDir(), "a.txt")
	first, _ := json.Marshal("重复问题\n\n" + attachHead + "\n- " + attached)
	add(`{"seq":1,"type":"user/message","data":{"id":"first","source":{"kind":"user"},"content":[{"type":"text","text":` + string(first) + `}]}}`)
	add(`{"seq":2,"type":"assistant/message","data":{"turn":1,"message":{"content":[{"type":"text","text":"第一条回答"}]}}}`)
	add(`{"seq":3,"type":"turn/end","data":{"reason":{"kind":"completed"}}}`)
	prefix := log.String()
	add(`{"seq":4,"type":"user/message","data":{"id":"second","source":{"kind":"user"},"content":[{"type":"text","text":"重复问题"}]}}`)
	add(`{"seq":5,"type":"assistant/message","data":{"turn":2,"message":{"content":[{"type":"text","text":"第二条回答"}]}}}`)
	add(`{"seq":6,"type":"turn/end","data":{"reason":{"kind":"completed"}}}`)
	path := func(sid string) string {
		return filepath.Join(s.App.Layout.IndexHome(), "sessions", sid, "events.jsonl")
	}
	write(path(id), log.String())
	s.saves.pending.Wait()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("回到这里") || !tt.HasText("编辑并重发") || !tt.HasText("从这条回复分叉") {
		t.Fatalf("missing controls: %v", tt.Texts())
	}
	s.mu.Lock()
	s.startChatAction(v, tk, 1, &chatAction{})
	s.mu.Unlock()
	until(t, tt, s, func() bool { return tk.branch == nil })
	if v.current == id {
		t.Fatalf("fork failed: %s", s.notice)
	}
	fork := v.tasks[v.current]
	if fork.meta.ForkedFrom != id {
		t.Fatal("fork does not know its source")
	}
	tt.Frame()
	if !tt.HasText("回到原任务") {
		t.Fatalf("no way back: %v", tt.Texts())
	}
	if len(fork.session.Entries) != 2 || len(tk.session.Entries) != 4 {
		t.Fatal("incorrect history")
	}
	if raw, err := os.ReadFile(path(v.current)); err != nil || string(raw) != prefix {
		t.Fatal("wrong Index log", err, string(raw))
	}
	s.mu.Lock()
	s.openTask(v, id)
	tk.input = "草稿"
	s.startChatAction(v, tk, 0, &chatAction{})
	s.mu.Unlock()
	until(t, tt, s, func() bool { return tk.branch == nil || !tk.branch.loading })
	if tk.branch == nil || !tk.branch.available {
		t.Fatalf("no restore option: %s", s.notice)
	}
	if !tk.branch.restore || tk.branch.files == nil {
		t.Fatalf("preview: %s", tk.branch.failure)
	}
	if err := tt.Click("回退对话和文件"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	until(t, tt, s, func() bool { return tk.branch == nil || tk.branch.failure != "" })
	n := v.tasks[v.current]
	if n == tk || n.input != "草稿\n\n重复问题" || len(n.session.Entries) != 0 {
		t.Fatalf("rewind failed: %v %v", n.input, tt.Texts())
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "before" {
		t.Fatal("files not restored")
	}
	if saved, _ := s.App.Tasks.Get(v.ws.ID, fork.meta.ID); fork.meta.ForkedFrom != n.meta.ID || saved.ForkedFrom != n.meta.ID {
		t.Fatal("fork points at the replaced task")
	}
	if !slices.Equal(composerAttach[&n.input], []string{attached}) {
		t.Fatalf("attachments: %v", composerAttach[&n.input])
	}
	if _, ok := s.App.Tasks.Get(v.ws.ID, id); ok {
		t.Fatal("old task is still listed")
	}
	var saved events.Snapshot
	if err := s.App.Tasks.LoadTranscript(v.ws.ID, n.meta.ID, &saved); err != nil || len(saved.Entries) != 0 {
		t.Fatal("stale transcript", err)
	}
	if b, err := os.ReadFile(path(n.meta.ID)); err != nil || len(b) != 0 {
		t.Fatal("stale Index log", err)
	}
}

func TestChatBranchGuards(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	tk := &taskView{meta: tasks.Task{Runtime: "index", ID: "chat-test"}, session: events.NewSession("chat-test")}
	tk.session.Entries = []*events.Entry{{Kind: events.User}, {Kind: events.Assistant, Text: "done"}, {Kind: events.User}, {Kind: events.Assistant, Text: "partial", Streaming: true}}
	tk.session.Status = "running"
	if s.chatReady(v, tk) || chatReply(tk, 0, 4) != -1 || chatReply(tk, 0, 2) != 1 {
		t.Fatal("accepted running turn")
	}
	if s.sideQuestion(v, tk, "/sideways") || len(s.chatCommands(v, tk, nil)) != 2 {
		t.Fatal("slash parsing")
	}
	// Other executors rewind and fork too (their session forked, or
	// rebuilt); /side and /btw stay Index's.
	for _, kind := range []string{"dsh", "pi", "codex", "claude-code", "terminal"} {
		tk.meta.Runtime = kind
		if s.chatSupported(v, tk) != (kind != "terminal") || len(s.chatCommands(v, tk, nil)) != 0 || s.sideQuestion(v, tk, "/btw question") {
			t.Fatalf("wrong offer for %s", kind)
		}
	}
}
