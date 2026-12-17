package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestChatRevisionWaitRestart(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	busy := &fakeBusy{exited: make(chan struct{}), on: []string{"other"}}
	defer close(busy.exited)
	s.mu.Lock()
	a.queued = []queuedMsg{{"1", "等待重启"}, {"2", "稍后"}}
	next := a.nextQueuedOnIdle()
	done := s.trackQueuedSend(v, a, next)
	s.mu.Unlock()
	if !s.App.WaitForRuntimeWithResult(v.ws.ID, a.meta.ID, next, "index", 0, busy, done) {
		t.Fatal("not waiting")
	}
	s.HangUpTerminals()
	d, err := s.App.Tasks.LoadComposer(v.ws.ID, a.meta.ID)
	if err != nil || len(d.Queue) != 2 || d.Queue[0].Text != "等待重启" || d.Queue[1].Text != "稍后" {
		t.Fatalf("dropped wait: %+v %v", d, err)
	}
}

func TestChatRevisionAcceptedOnlyOnce(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	done := s.trackQueuedSend(v, a, "重复")
	failed := s.trackQueuedSend(v, a, "重复")
	s.flushDrafts()
	s.mu.Unlock()
	done(nil)
	failed(errors.New("未接收"))
	done(nil)
	s.saves.pending.Wait()
	d, err := s.App.Tasks.LoadComposer(v.ws.ID, a.meta.ID)
	if err != nil || len(d.Queue) != 1 || d.Queue[0].Text != "重复" || len(a.queued) != 1 || len(a.chat.inFlight) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestChatRevisionFailedDeleteRetryOnQuit(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	a.queued = []queuedMsg{{"1", "不可重发"}}
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
	// Replace the directory with a regular file to force an error even as root.
	dir := filepath.Join(s.App.Tasks.Dir, v.ws.ID, "composer")
	if err := os.Rename(dir, dir+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.removeQueued(a, "1")
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
	if !a.chat.saved.failed.Load() {
		t.Fatal("failed write marked clean")
	}
	if err := os.Rename(dir, dir+".blocked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".bak", dir); err != nil {
		t.Fatal(err)
	}
	s.HangUpTerminals()
	d, err := s.App.Tasks.LoadComposer(v.ws.ID, a.meta.ID)
	if err != nil || len(d.Queue) != 0 || a.chat.saved.failed.Load() {
		t.Fatalf("delete not retried: %+v %v", d, err)
	}
}

func TestChatRevisionResumeAfterQueueAction(t *testing.T) {
	for _, action := range []string{"保存", "取消", "确认删除", "取消删除", "停止"} {
		t.Run(action, func(t *testing.T) {
			s, tt := newShell(t)
			_, a, _ := taskDrafts(t, s, tt)
			s.mu.Lock()
			s.startErr = "模拟启动失败"
			a.queued = []queuedMsg{{"1", "队首"}, {"2", "第二条"}}
			click := action
			if strings.Contains(action, "删除") {
				a.chat.deleting = "2"
				if action == "取消删除" {
					click = "取消"
				}
			} else {
				a.chat.editing, a.chat.editText = "2", "编辑后"
			}
			if action == "停止" {
				a.stopping = true
				click = "取消"
			}
			next := a.nextQueuedOnIdle()
			s.mu.Unlock()
			if next != "" {
				t.Fatal("dispatched during edit")
			}
			tt.Frame()
			tt.Frame()
			if err := tt.Click(click); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Frame()
			tt.Frame()
			if action == "停止" {
				if a.err != "" || a.chat.resumeQueue {
					t.Fatal("stop was ignored")
				}
				return
			}
			if !strings.Contains(a.err, "模拟启动失败") || a.chat.resumeQueue || len(a.queued) == 0 || a.queued[0].text != "队首" {
				t.Fatalf("did not attempt FIFO send: %q %+v", a.err, a.queued)
			}
			if action == "确认删除" && len(a.queued) != 1 || action == "保存" && a.queued[1].text != "编辑后" {
				t.Fatal(a.queued)
			}
		})
	}
}

func TestChatRevisionScreenshotRestart(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	path, err := s.stageImage([]byte("clipboard"))
	composerAttach[&a.input] = []string{path}
	s.flushDrafts()
	s.mu.Unlock()
	if err != nil || filepath.Dir(path) != filepath.Join(s.App.Layout.Root, "draft-images") {
		t.Fatal(path, err)
	}
	s.saves.pending.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pasted = nil
	fresh := s.addTask(v, a.meta)
	text, err := s.withAttachments(&fresh.input, "图")
	_, files := splitAttachments(text)
	if err != nil || len(files) != 1 {
		t.Fatal(text, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil || string(b) != "clipboard" {
		t.Fatal(err, string(b))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("staging image not released")
	}
}

func TestChatRevisionAsyncSearch(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	tail := &events.Entry{Kind: events.Assistant, Key: "stream", Streaming: true, Text: strings.Repeat("大段文字", 40000) + "后台命中"}
	a.session.Entries = append(a.session.Entries, tail)
	first := s.searchChats("后台命中")
	d := a.chat.search
	if len(first) != 0 || d == nil || !d.busy || d.index != nil {
		s.mu.Unlock()
		t.Fatal("indexed on UI thread")
	}
	for i := 0; i < 100; i++ {
		tail.Text += "!"
		s.searchChats("后台命中")
		if d != a.chat.search || !d.busy {
			s.mu.Unlock()
			t.Fatal("restarted worker per delta")
		}
	}
	tail.Text = "更新过的内容"
	tail.Streaming = false
	s.mu.Unlock()
	for deadline := time.Now().Add(6 * time.Second); ; {
		s.mu.Lock()
		got := s.searchChats("更新过的内容")
		s.mu.Unlock()
		if len(got) == 1 && got[0].id == a.meta.ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stream update lost")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestChatRevisionLongFind(t *testing.T) {
	for _, sep := range []string{"", "\n\n"} {
		t.Run(map[bool]string{true: "wrapped", false: "blocks"}[sep == ""], func(t *testing.T) {
			s, tt := newShell(t)
			_, a, _ := taskDrafts(t, s, tt)
			r := ev{sid: a.meta.ID, seq: 1}
			r.say(s, 1, 1, "命中"+sep+strings.Repeat("中文😀正文很长", 420)+sep+"再命中")
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Type("命中")
			frames := func() {
				for i := 0; i < 6; i++ {
					tt.Frame()
				}
			}
			frames()
			top := a.scroll.Y
			if !tt.HasText("1/2") || top > 150 || a.chat.reader.reveal {
				t.Fatalf("first hit: %f/%f reveal=%t", top, a.scroll.MaxY, a.chat.reader.reveal)
			}
			if err := tt.Click("下一个"); err != nil {
				t.Fatal(err)
			}
			frames()
			if !tt.HasText("2/2") || a.scroll.Y <= top+400 || a.scroll.Y < a.scroll.MaxY-150 {
				t.Fatalf("second hit: %f/%f reveal=%t", a.scroll.Y, a.scroll.MaxY, a.chat.reader.reveal)
			}
			if err := tt.Click("上一个"); err != nil {
				t.Fatal(err)
			}
			frames()
			if a.scroll.Y > 150 {
				t.Fatalf("previous hit: %f", a.scroll.Y)
			}
		})
	}
}

func TestChatRevisionTerminalConversation(t *testing.T) {
	for _, program := range []string{termsess.Codex, termsess.Claude} {
		t.Run(program, func(t *testing.T) {
			s, tt := newShell(t)
			v, _, b := taskDrafts(t, s, tt)
			v.ws.Dir = t.TempDir()
			meta := tasks.Task{ID: "term-demo", Title: "本机会话", Terminal: &tasks.Terminal{Program: program, View: viewTerminal, Exited: true}}
			rec := termsess.Records{Dir: s.App.TerminalDir(meta.ID)}
			if err := rec.SaveConversation(events.Snapshot{Seq: 2, Entries: []events.Entry{{Kind: events.User, Text: "之前的终端提问"}, {Kind: events.Assistant, Text: "可选择的终端回复"}}}); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
			s.mu.Unlock()
			var results []chatResult
			until(t, tt, s, func() bool { results = s.searchChats("终端回复"); return len(results) > 0 })
			s.mu.Lock()
			results[0].open()
			a := v.tasks[meta.ID]
			s.mu.Unlock()
			tt.Frame()
			tt.Frame()
			if a == nil || termView(a) != viewConversation || !tt.HasText("1/1") || a.chat.reader.target == "" {
				t.Fatalf("cold navigation: %v", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			click := func(name string) {
				t.Helper()
				if err := tt.Click(name); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Frame()
				tt.Frame()
			}
			click("消息目录")
			if !tt.HasText("之前的终端提问") {
				t.Fatal("missing directory", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			if _, ok := tt.Find("查找对话"); !ok {
				t.Fatal("no search")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			// Replay is an in-memory PTY with no command or user CLI attached.
			term := historyTerminal("", []byte("ready"), vterm.Font{})
			if term == nil {
				t.Fatal("no replay terminal")
			}
			defer term.Close()
			s.mu.Lock()
			a.term.term, a.term.sessionStarted = term, true
			s.mu.Unlock()
			tt.Frame()
			tt.Frame()
			click("消息")
			tt.Key(0, ui.KeyUp)
			tt.Frame()
			if a.input != "之前的终端提问" {
				t.Fatal(a.input)
			}
			tt.Key(0, ui.KeyDown)
			tt.Frame()
			tt.Type("@chat-b")
			tt.Frame()
			tt.Frame()
			if _, ok := tt.Find("提及 " + taskTitle(b)); !ok {
				t.Fatal("missing mention", tt.Texts())
			}
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			tt.Frame()
			if !strings.Contains(a.input, "@「任务 ") {
				t.Fatal(a.input)
			}
			rect, ok := tt.Find("可选择的终端回复")
			if !ok {
				t.Fatal(tt.Texts())
			}
			y := rect.Y + rect.H/2
			tt.Press(rect.X+1, y)
			tt.Move(rect.X+64, y)
			tt.Release(rect.X+64, y)
			tt.Frame()
			click("引用到回复")
			if !strings.Contains(a.input, "> 可选") {
				t.Fatal(a.input)
			}
			s.mu.Lock()
			path, err := s.stageImage([]byte("terminal clipboard"))
			a.term.attach = []string{path}
			s.flushDrafts()
			s.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			s.saves.pending.Wait()
			s.mu.Lock()
			fresh := s.addTask(v, a.meta)
			s.mu.Unlock()
			if fresh.input != a.input || len(fresh.term.attach) != 1 || fresh.term.attach[0] != path {
				t.Fatalf("lost terminal draft %q %v", fresh.input, fresh.term.attach)
			}
		})
	}
}
