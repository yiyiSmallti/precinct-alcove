package shell

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestDeskKeyboardFollowsSelection(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	a, b := v.tasks["chat-a"], v.tasks["chat-b"]
	a.session.Status, b.session.Status = "running", "running"
	s.deskStart(v, tabs.Right)
	s.openTask(v, b.meta.ID)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Type("保留草稿")
	if a.input != "保留草稿" || v.current != "chat-a" {
		t.Fatalf("pointer selection %q %q %q", v.current, a.input, b.input)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Type("只给乙")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.input != "保留草稿" || len(a.queued) != 0 || len(b.queued) != 1 || b.queued[0].text != "只给乙" {
		t.Fatalf("wrong recipient: %q drafts %q %q queues %v %v", v.current, a.input, b.input, a.queued, b.queued)
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Type("继续")
	if a.input != "保留草稿继续" || b.input != "" {
		t.Fatalf("reverse %q %q", a.input, b.input)
	}
	s.mu.Lock()
	s.deskStart(v, tabs.Down)
	s.mu.Unlock()
	tt.Frame()
	tt.Type("空白")
	if a.input != "保留草稿继续" || b.input != "" {
		t.Fatal("empty pane left old input focused")
	}
}

// Every way to another pane moves the keyboard, not only Ctrl+Tab: a
// closing palette gives focus back to whatever held it before.
func TestDeskPaletteAndTabClickMoveKeyboard(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	a, b := v.tasks["chat-a"], v.tasks["chat-b"]
	s.deskStart(v, tabs.Right)
	s.openTask(v, b.meta.ID)
	s.openTask(v, a.meta.ID)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	tt.Type("甲")
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Type("任务乙")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if s.palette.open || v.current != "chat-b" {
		t.Fatalf("palette did not open the task: %q", v.current)
	}
	tt.Type("乙")
	if a.input != "甲" || b.input != "乙" {
		t.Fatalf("after palette: %q %q", a.input, b.input)
	}
	r := deskRect(t, tt, "关闭标签「任务甲」")
	tt.ClickAt(r.X-20, r.Y+r.H/2)
	tt.Frame()
	tt.Frame()
	tt.Type("二")
	if v.current != "chat-a" || a.input != "甲二" || b.input != "乙" {
		t.Fatalf("after tab click: %q %q %q", v.current, a.input, b.input)
	}
}

func TestDeskSplitKeepsWorktree(t *testing.T) {
	for _, kind := range []tabs.Kind{tabs.Tree, tabs.Changes} {
		t.Run(string(kind), func(t *testing.T) {
			s, v, tt := testDesk(t)
			wt := t.TempDir()
			s.mu.Lock()
			v.tasks["chat-a"].meta.Worktree = &worktree.Info{Path: wt}
			s.deskStart(v, tabs.Right)
			s.mu.Unlock()
			tt.Frame()
			tt.Frame()
			item := "文件"
			if kind == tabs.Changes {
				item = "改动"
			}
			chooseDeskItem(t, tt, "打开标签", item)
			got := v.desk.layout.Root.Second.Selected()
			if got == nil || got.Kind != kind || got.TaskID != "chat-a" || deskDir(v, got.TaskID) != wt {
				t.Fatalf("wrong context %+v", got)
			}
		})
	}
}

func TestDeskPromoteCLIScreen(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: "term-cli", Title: "命令行测试", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Codex, View: viewConversation, Exited: true}})
	tk.term = &termState{}
	s.openTask(v, tk.meta.ID)
	st := s.sideOf(v)
	side := sideTab{kind: tabTerminal, task: tk.meta.ID, id: tabIDTerminal(tk.meta.ID)}
	st.tab(side)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	// Target the strip in the right column, not the task's title.
	r := deskRect(t, tt, "关闭「命令行测试」")
	tt.RightClickAt(r.X-16, r.Y+r.H/2)
	if err := tt.ChooseMenuItem("移至右侧分栏"); err != nil {
		t.Fatal(err, tt.Menu(), tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	l := v.desk.layout
	if l == nil || l.Root.Second == nil || l.Root.Second.Active != deskTerminal(v, tk.meta.ID).Key() || l.Root.First.Active != deskTask(tk.meta.ID).Key() || st.find(side.id) != nil || !v.desk.terminalVisible(tk.meta.ID) {
		t.Fatalf("missing CLI split %#v", l)
	}
	deskRect(t, tt, "关闭标签「终端 · 命令行测试」")
	if !tt.HasText("终端已退出") || !tt.HasText("这个会话没有可显示的对话记录") {
		t.Fatal(tt.Texts())
	}
}

// With the live screen in its own tab the task's tab shows the conversation,
// so the slip drawn there is the one the shortcut answers.
func TestDeskConversationKeepsSlipShortcut(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := s.addTask(v, tasks.Task{ID: "term-cli", Title: "命令行测试", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Codex, View: viewTerminal, Exited: true}})
	tk.term = &termState{}
	ask := &approval{req: alrt.ApprovalRequest{SessionID: tk.meta.ID, RequestID: "r", ToolName: "bash"}}
	v.approvals = []*approval{ask}
	s.openTask(v, tk.meta.ID)
	s.deskStart(v, tabs.Center)
	if termView(tk) != viewTerminal || s.firstSlip() != nil {
		t.Fatal("the screen hides the slip")
	}
	l := v.desk.layout
	conversation := l.Group(l.Focus)
	l.Open(l.Split(conversation, tabs.Right), deskTerminal(v, tk.meta.ID))
	l.Select(conversation, deskTask(tk.meta.ID).Key())
	if got := s.firstSlip(); got != any(ask) {
		t.Fatalf("visible slip not targeted: %v", got)
	}
	s.gitReview = &gitReview{}
	if got := s.firstSlip(); got != nil {
		t.Fatalf("the conflict page covers the slip, still targeted: %v", got)
	}
	s.gitReview = nil
}

func TestDeskSaveCoalescesAndRestores(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	path := d.path
	for i := 0; i < 25; i++ {
		d.layout.Root.Tabs[0].Color = i % 5
		d.dirty = true
		d.flush(s, v)
	}
	// The writer cannot take Shell.mu until unlock. Neither the file nor a
	// backup should have been touched by any of the UI edits.
	_, stat := os.Stat(path)
	d.layout.Root.Tabs[0].Color = 1
	restored, err := s.loadDesk(path)
	s.mu.Unlock()
	if !os.IsNotExist(stat) || err != nil || restored.Root.Selected().Color != 4 {
		t.Fatal("synchronous or aliased save", stat, err)
	}
	s.saves.pending.Wait()
	got, err := tabs.Load(path)
	if err != nil || got.Root.Selected().Color != 4 {
		t.Fatal("lost latest snapshot", err)
	}
	s.mu.Lock()
	s.saveDesk(path, nil)
	s.mu.Unlock()
	s.saves.pending.Wait()
	if got, err := tabs.Load(path); got != nil || err != nil {
		t.Fatal("failed to reset", got, err)
	}
}

func TestDeskWindowOwnsCardAndVault(t *testing.T) {
	s, v, main := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	tk := v.tasks["chat-b"]
	called := false
	s.NewOpenUI = func() (*mygo.WebView, error) { t.Fatal("used main window"); return nil, nil }
	w := &deskWindow{tab: deskTask(tk.meta.ID), win: &mygo.Window{}, newOpenUI: func() (*mygo.WebView, error) { called = true; return nil, errors.New("headless") }}
	v.desk.windows = map[string]*deskWindow{w.tab.Key(): w}
	end := s.beginDeskFrame(w)
	b := &openUIBlock{}
	b.mount(s)
	s.openUIViews = map[*openUIBlock]bool{b: true}
	s.openVault(v, &tk.input)
	f := s.vault
	f.master = "unfinished"
	end()
	s.mu.Unlock()
	main.Frame()
	main.Frame()
	if !called || b.owner != w || s.vault != f || f.master != "unfinished" {
		t.Fatal("main frame interfered with child")
	}
	if _, ok := s.openUIViews[b]; !ok {
		t.Fatal("main frame swept child card")
	}
	child := ui.NewTester(func(c *ui.Context) { s.deskWindowView(c, v, w) }, 900, 750)
	child.Frame()
	child.Frame()
	deskRect(t, child, "主密码输入框")
	main.Frame()
	if s.vault != f || f.master != "unfinished" {
		t.Fatal("child form cleared")
	}
	s.mu.Lock()
	ask := &vaultAsk{task: tk, answer: make(chan bool, 1)}
	tk.vaultAsk, f.ask = ask, ask
	s.mu.Unlock()
	main.Frame()
	if len(ask.answer) != 0 {
		t.Fatal("spurious rejection")
	}
	s.mu.Lock()
	s.returnDesk(v, w)
	s.mu.Unlock()
	if len(ask.answer) != 1 || <-ask.answer || f.master != "" || s.vault != nil {
		t.Fatal("form not cleaned on actual close")
	}
}

func TestDeskDisposeWorkspace(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := &v.desk
	d.pages = map[string]*deskPage{"a": {}, "b": {}}
	d.returnURLs = map[string]string{"page": "https://example.invalid/"}
	w := &deskWindow{tab: deskTask("chat-a")}
	d.windows = map[string]*deskWindow{w.tab.Key(): w}
	s.extraWeb = map[string]*browserTab{"w|web:main-1": {}, "w|web:main-2": {}, "w|web:3": {}, "ww|web:main-1": {}}
	s.disposeDesk("w")
	s.returnDesk(v, w)
	if len(d.pages)+len(d.windows)+len(d.returnURLs) != 0 || len(s.extraWeb) != 1 || s.extraWeb["ww|web:main-1"] == nil {
		t.Fatal("cross-workspace cleanup or leaked pages")
	}
}

func TestDeskBrowserMovePrompt(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for _, action := range []string{"移到新窗口", "移回主窗口"} {
			p := deskMovePrompt(nil, action, platform)
			if p.DefaultButton != p.CancelButton || p.Buttons[p.CancelButton] != "取消" || p.Buttons[0] != action || !strings.Contains(p.Detail, "丢失") || (platform == "windows" && !strings.Contains(p.Detail, "只能恢复网址")) {
				t.Fatal(p)
			}
		}
	}
}

func TestDeskBrowserReturnIsTransactional(t *testing.T) {
	s, v, _ := testDesk(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	tab := d.layout.NewPage()
	id := v.ws.ID + "|" + tab.Resource
	source := &browserTab{url: "https://example.invalid/editor"}
	w := &deskWindow{tab: tab, group: d.layout.Focus, browser: source}
	d.windows = map[string]*deskWindow{tab.Key(): w}
	s.extraWeb = map[string]*browserTab{id: source}
	for _, err := range []error{nil, errors.New("restore failed")} {
		w.returning = true
		if s.finishBrowserReturn(v, w, nil, err) || w.returning || d.windows[tab.Key()] != w || s.extraWeb[id] != source || w.browser != source {
			t.Fatal("cancel or failure discarded the child")
		}
	}
	restored := &browserTab{}
	if !s.finishBrowserReturn(v, w, restored, nil) || s.extraWeb[id] != restored || d.selected().Key() != tab.Key() || len(d.returnURLs) != 0 {
		t.Fatal("did not install restored native page")
	}
	s.returnDesk(v, w)
	if s.extraWeb[id] != restored {
		t.Fatal("late child close discarded restored view")
	}
}
