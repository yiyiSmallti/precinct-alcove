package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func TestChatToolsDraftQueueRestart(t *testing.T) {
	s, tt := newShell(t)
	v, a, b := taskDrafts(t, s, tt)
	s.mu.Lock()
	a.input = "保留草稿"
	b.input = "乙的输入"
	key := "t:" + v.ws.ID + "/" + a.meta.ID
	*s.previewDraft(key) = "看板输入"
	a.queued = []queuedMsg{{"a", "原文"}, {"b", "另一条"}}
	a.moveQueued("a", 1)
	a.chat.editing = "a"
	if a.nextQueuedOnIdle() != "" {
		t.Fatal("dispatched during edit")
	}
	a.editQueued("a", "修改")
	a.pendingImmediate = "打断"
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.previewDrafts, key)
	fresh := s.addTask(v, a.meta)
	if *s.previewDraft(key) != "看板输入" {
		t.Fatal("preview lost")
	}
	if fresh.input != "保留草稿" || len(fresh.queued) != 3 || fresh.queued[0].text != "打断" || fresh.queued[1].id != "b" || fresh.queued[2].text != "修改" {
		t.Fatalf("restored %q %+v", fresh.input, fresh.queued)
	}
	s.removeQueued(fresh, "b")
	if fresh.nextQueuedOnIdle() != "打断" || fresh.nextQueuedOnIdle() != "修改" {
		t.Fatal("wrong FIFO order")
	}
	fresh.input = ""
	*s.previewDraft(key) = ""
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
	s.mu.Lock()
	if d, err := s.App.Tasks.LoadComposer(v.ws.ID, a.meta.ID); err != nil || d.Draft != "" || len(d.Queue) > 0 {
		t.Fatalf("resurrected %+v %v", d, err)
	}
	if d, _ := s.App.Tasks.LoadComposer(v.ws.ID, b.meta.ID); d.Draft != "乙的输入" {
		t.Fatalf("crossed drafts %+v", d)
	}
}

func TestChatToolsEditorAndFind(t *testing.T) {
	s, tt := newShell(t)
	v, a, b := taskDrafts(t, s, tt)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("消息")
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if a.input != "任务 chat-a" {
		t.Fatalf("recall: %q", a.input)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if a.input != "" {
		t.Fatalf("forward: %q", a.input)
	}
	v.ws.Dir = t.TempDir()
	tt.Type("参考 @chat-b")
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("提及 " + taskTitle(b)); !ok {
		t.Fatalf("missing task: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !strings.Contains(a.input, "@「任务 ") || !strings.Contains(a.input, "chat-b") {
		t.Fatalf("mention: %q", a.input)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("CHAT")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("1/1") || a.chat.reader.target == "" {
		t.Fatalf("missing match %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chat.reader.finding {
		t.Fatal("did not close")
	}
	click("消息目录")
	if !tt.HasText("消息目录") {
		t.Fatalf("no outline %v", tt.Texts())
	}
	tt.Type("没有这句")
	tt.Frame()
	if !tt.HasText("没有匹配的提问") {
		t.Fatalf("the outline did not filter %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chat.reader.outline {
		t.Fatal("Escape left the outline open")
	}
	click("消息目录")
	click("定位 任务 chat-a")
	if a.chat.reader.outline || a.chat.reader.target == "" {
		t.Fatal("picking a prompt did not jump and close the outline")
	}
	// The button that opened it closes it.
	click("消息目录")
	click("消息目录")
	if a.chat.reader.outline {
		t.Fatal("the button did not close the outline")
	}
}

func TestChatToolsSearchBody(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	r := ev{sid: a.meta.ID, seq: 1}
	r.say(s, 1, 1, "这条回复包含 UniqueNeedle，标题没有。")
	tt.Frame()
	// The first lookup schedules indexing without blocking the frame.
	until(t, tt, s, func() bool { return len(s.searchCommands(nil, "uniqueneedle")) > 0 })
	s.mu.Lock()
	defer s.mu.Unlock()
	results := s.searchCommands(nil, "uniqueneedle")
	if len(results) != 1 || !strings.Contains(results[0].sub, "UniqueNeedle") {
		t.Fatalf("palette: %+v", results)
	}
	s.boardSearch = "UNIQUENEEDLE"
	rows := s.filterTaskRows(s.boardRows())
	if len(rows) != 1 || rows[0].tk != a || rows[0].open == nil {
		t.Fatalf("board: %+v", rows)
	}
	rows[0].open()
	if v.current != a.meta.ID || !a.chat.reader.finding {
		t.Fatal("board did not open find")
	}
	a.session.Entries[len(a.session.Entries)-1].Text = "替换"
	if len(s.searchChats(s.boardSearch)) != 0 {
		t.Fatal("stale body")
	}
}

func TestChatToolsUnicodeAndSelection(t *testing.T) {
	text := "甲😀你好\n"
	got := selectedProse([]ui.SelectedText{{Text: text, Start: 1, End: 3}, {Text: "再见", Start: 0, End: 2}})
	if quoteDraft("草稿", got) != "草稿\n\n> 😀你\n> 再见\n\n" {
		t.Fatal(got)
	}
	hits := chatHits([]chatLine{{"a", "甲Ａb ＡB", true}}, "ａB")
	if len(hits) != 2 || hits[0].offset != 1 || hits[1].offset != 4 {
		t.Fatalf("%v", hits)
	}
	if n, _ := mentionAt([]rune("x@y"), 3); n >= 0 {
		t.Fatal("email")
	}
	m := mention{"文件", "目录/a b.go", ""}
	if got := mentionSpans([]rune("看" + m.token() + " ")); len(got) != 1 || got[0][0] != 1 {
		t.Fatal(got)
	}
	var ed chatEditor
	lines := []chatLine{{"a", "一", true}, {"b", "一", true}, {"c", "二", true}, {"d", "回答", false}}
	if v, ok := ed.recall(lines, "", true); !ok || v != "二" {
		t.Fatal(v)
	}
	if v, ok := ed.recall(lines, "二", true); !ok || v != "一" || ed.historyID != "b" {
		t.Fatal(v)
	}
	if _, ok := ed.recall(lines, "编辑", false); ok {
		t.Fatal("overwrote edit")
	}
}

func TestChatToolsMentionPaths(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "目录", "a b.go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	items := mentionFiles(dir)
	if len(items) != 2 || items[0].kind != "文件夹" || items[1].name != "目录/a b.go" {
		t.Fatal(items)
	}
}

func TestChatToolsIdlePreferenceAndGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat-settings.json")
	original := []byte(`{"future":{"v":7}}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveIdlePreference(path, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path + ".bak")
	if string(b) != string(original) {
		t.Fatal("missing backup")
	}
	b, _ = os.ReadFile(path)
	var fields map[string]any
	if json.Unmarshal(b, &fields) != nil || fields["future"] == nil || fields["idleCompact"] != true {
		t.Fatal(string(b))
	}
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creds = []credentials.Credential{{ID: "model", Model: "test"}}
	s.chatTools.idle.Enabled = true
	a.session.Context = 200000
	a.session.Apply("session.event", json.RawMessage(`{"sessionId":"chat-a","event":{"type":"turn/end","seq":4,"data":{"reason":"completed"}}}`))
	a.session.Status = "idle"
	s.armIdleCompact(v, a)
	if a.chat.idle == nil {
		t.Fatalf("did not arm: ended=%v waiting=%v", a.session.TurnEnded(), v.waiting(a))
	}
	a.chat.idle.since = s.nowT().Add(-54 * time.Minute)
	a.queued = []queuedMsg{{"a", "不要打断"}}
	s.fireIdleCompact(v, a, a.chat.idle)
	if a.starting || a.chat.idle != nil {
		t.Fatal("queue must fence compaction")
	}
	a.queued = nil
	a.session.Context = 199999
	if s.idleRoute(v, a) != "" {
		t.Fatal("small context")
	}
	a.session.Context = 220000
	s.settings.Compaction.Off = true
	if s.idleRoute(v, a) != "" {
		t.Fatal("disabled")
	}
}

func TestChatToolsQuoteUI(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	r := ev{sid: a.meta.ID, seq: 1}
	r.say(s, 1, 1, "可选择的回复正文")
	tt.Frame()
	tt.Frame()
	rect, ok := tt.Find("可选择的回复正文")
	if !ok {
		t.Fatal(tt.Texts())
	}
	y := rect.Y + rect.H/2
	tt.Press(rect.X+1, y)
	tt.Move(rect.X+64, y)
	tt.Release(rect.X+64, y)
	tt.Frame()
	if err := tt.Click("引用到回复"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if !strings.HasPrefix(a.input, "> 可选") {
		t.Fatalf("got %q", a.input)
	}
}

func TestChatToolsColdTranscript(t *testing.T) {
	s, tt := newShell(t)
	v, _, b := taskDrafts(t, s, tt)
	r := ev{sid: b.meta.ID, seq: 1}
	r.say(s, 1, 1, "重启前的正文")
	s.saves.pending.Wait()
	s.mu.Lock()
	err := s.App.Tasks.SaveTranscript(v.ws.ID, b.meta.ID, b.session.Snapshot())
	delete(v.tasks, b.meta.ID)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		s.mu.Lock()
		hits := s.searchChats("重启前")
		loaded := v.tasks[b.meta.ID] != nil
		s.mu.Unlock()
		if loaded {
			t.Fatal("search opened a task")
		}
		if len(hits) > 0 {
			if len(hits) != 1 || hits[0].id != b.meta.ID {
				t.Fatal(hits)
			}
			s.mu.Lock()
			hits[0].open()
			opened := v.current == b.meta.ID && v.tasks[b.meta.ID] != nil && v.tasks[b.meta.ID].chat.reader.finding
			s.mu.Unlock()
			if !opened {
				t.Fatal("could not open cold result")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unopened transcript was not indexed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestChatToolsContextWarning(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	s.creds = []credentials.Credential{{ID: "c1", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
	_, limit := s.runModel(*s.defaultCred())
	a.session.Context = limit
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if err := tt.Click("填入压缩命令"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if a.input != "/compact" || a.starting {
		t.Fatal("expected an unsent command", a.input)
	}
	if _, ok := tt.Find("填入压缩命令"); ok {
		t.Fatal("must not overwrite a draft")
	}
}

func TestChatToolsQueueMenu(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	a.queued = []queuedMsg{{"1", "甲"}, {"2", "乙"}, {"3", "丙"}, {"4", "丁"}}
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%v %v", err, tt.Texts())
		}
		tt.Frame()
		tt.Frame()
	}
	click("管理排队消息")
	click("下移")
	if a.queued[0].id != "2" {
		t.Fatalf("reorder: %+v", a.queued)
	}
	click("管理排队消息")
	click("编辑消息")
	click("编辑排队消息")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("新内容")
	tt.Frame()
	click("保存")
	if a.queued[0].text != "新内容" {
		t.Fatalf("edit: %+v", a.queued)
	}
	click("管理排队消息")
	click("删除消息…")
	if len(a.queued) != 4 {
		t.Fatal("removed before confirmation")
	}
	click("确认删除")
	if len(a.queued) != 3 || a.queued[0].id != "1" {
		t.Fatal(a.queued)
	}
}
