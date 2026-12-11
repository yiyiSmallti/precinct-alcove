package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// 右栏的多标签（结构 v2）：文件、改动、终端（可多个）、浏览器（可多个）、
// 后台、Office；关掉当前标签切到相邻的；每个任务记住自己的标签。

func sideNow(t *testing.T, s *Shell, v *wsView) sideState {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sideOf(v)
	if st == nil {
		t.Fatal("the page has no right column")
	}
	return *st
}

// frontTitle is the tab in front's name, "" when none is open.
func frontTitle(t *testing.T, s *Shell, v *wsView) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sideOf(v)
	if t := st.front(); t != nil {
		return s.tabTitle(*t, v)
	}
	return ""
}

// clickTreeName clicks a file already shown in the tree.
func clickTreeName(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; {
		tt.Frame()
		if err := tt.Click(name); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not show in the tree; texts: %v", name, tt.Texts())
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// TestSidePanelFileTabs: the tree opens two files as two tabs; a click on the
// open one switches back; closing a tab brings its neighbour to the front.
func TestSidePanelFileTabs(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	s.mu.Lock()
	s.sideOf(v).width = 620
	s.mu.Unlock()

	openTreeFile(t, tt, "a.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && filepath.Base(s.previewOf(v).path) == "a.go" })
	clickTreeName(t, tt, "b.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && filepath.Base(s.previewOf(v).path) == "b.go" })
	tt.Frame()

	st := sideNow(t, s, v)
	if len(st.tabs) != 2 {
		t.Fatalf("%d tabs, want two files: %+v", len(st.tabs), st.tabs)
	}
	// Both tabs are on screen.
	for _, want := range []string{"a.go", "b.go"} {
		if !tt.HasText(want) {
			t.Errorf("the tab strip lost %q; texts: %v", want, tt.Texts())
		}
	}
	// The file clicked before is still open: its tab comes back.
	if err := tt.Click("a.go"); err != nil {
		t.Fatalf("click a.go's tab: %v", err)
	}
	tt.Frame()
	if got := frontTitle(t, s, v); got != "a.go" {
		t.Fatalf("the front tab is %q, want a.go", got)
	}

	// Closing a file tab brings the one after it to the front.
	if err := tt.Click("关闭「a.go」"); err != nil {
		t.Fatalf("close a.go: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if got := frontTitle(t, s, v); got != "b.go" {
		t.Fatalf("after closing a.go the front tab is %q", got)
	}
	if s.previewOf(v) == nil || filepath.Base(s.previewOf(v).path) != "b.go" {
		t.Fatalf("the preview did not move to b.go")
	}
	_ = dir
}

// TestSidePanelTerminalTabs: the ＋ menu opens a tab for each terminal
// session, and they switch like any other.
func TestSidePanelTerminalTabs(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := openWorkspace(s, "rt-term")
	s.mu.Lock()
	for _, m := range []tasks.Task{
		{ID: "term-a", Title: "终端 A", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Shell}},
		{ID: "term-b", Title: "终端 B", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Shell}},
	} {
		s.addTask(v, m)
		v.tasks[m.ID].term = &termState{}
	}
	s.sideOf(v).width = 620
	s.mu.Unlock()
	tt.Frame()

	for _, want := range []string{"终端 · 终端 A", "终端 · 终端 B"} {
		if err := tt.Click("打开"); err != nil {
			t.Fatalf("no ＋ menu: %v; texts: %v", err, tt.Texts())
		}
		tt.Frame()
		if err := tt.Click(want); err != nil {
			t.Fatalf("the ＋ menu has no %q: %v; texts: %v", want, err, tt.Texts())
		}
		tt.Frame()
	}
	st := sideNow(t, s, v)
	if len(st.tabs) != 2 {
		t.Fatalf("%d tabs, want two terminals: %+v", len(st.tabs), st.tabs)
	}
	if got := frontTitle(t, s, v); got != "终端 B" && got != "终端 A" {
		t.Fatalf("the front tab is %q", got)
	}
	// At the default width the strip still names both: a terminal tab is
	// short.
	for _, want := range []string{"终端 A", "终端 B"} {
		if !tt.HasText(want) {
			t.Errorf("the strip lost %q; texts: %v", want, tt.Texts())
		}
	}
}

// TestSidePanelTabsPerTask: each task keeps its own tabs; going to another
// task and back finds them again.
func TestSidePanelTabsPerTask(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	tt.SetSize(1280, 860)
	v, _ := editWS(t, s, tt, map[string]string{"a.go": "package a\n"})
	for _, id := range []string{"task-a", "task-b"} {
		r := &ev{sid: id}
		r.status(s, "running")
		r.user(s, "任务 "+id)
	}
	s.mu.Lock()
	s.sideOf(v).width = 620
	s.mu.Unlock()
	openPage(s, v, "task-a")
	tt.Frame()
	openTreeFile(t, tt, "a.go")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	opened := frontTitle(t, s, v)

	// Another task: its column is its own.
	openPage(s, v, "task-b")
	tt.Frame()
	if st := sideNow(t, s, v); len(st.tabs) != 0 {
		t.Fatalf("the other task inherited %d tabs", len(st.tabs))
	}

	// Back: the file tab is still there, in front.
	openPage(s, v, "task-a")
	tt.Frame()
	if got := frontTitle(t, s, v); got != opened {
		t.Fatalf("the task's tab came back as %q, want %q", got, opened)
	}
	if !tt.HasText("关闭预览") {
		t.Errorf("the file did not come back; texts: %v", tt.Texts())
	}
}

// TestSidePanelContextPopover: the composer's ring shows the share taken, and
// a click opens the context window with the task's facts.
func TestSidePanelContextPopover(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, map[string]string{"a.go": "package a\n"})
	r := &ev{sid: "task-ctx"}
	r.status(s, "running")
	r.user(s, "跑一下")
	openPage(s, v, "task-ctx")
	r.tool(s, "c1", "bash", `{"command":"ls"}`, "a.go", true)
	r.status(s, "idle")
	s.mu.Lock()
	v.tasks["task-ctx"].session.Context = 380000
	v.tasks["task-ctx"].meta.Worktree = nil
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("上下文") {
		t.Fatalf("no context ring under the box; texts: %v", tt.Texts())
	}
	if err := tt.Click("上下文"); err != nil {
		t.Fatalf("click 上下文: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"工作目录", "设备", "执行者", "步数"} {
		if !tt.HasText(want) {
			t.Errorf("the context window has no %q; texts: %v", want, tt.Texts())
		}
	}
	if !tt.HasText(filepath.Base(dir)) {
		t.Errorf("the context window does not name the working folder; texts: %v", tt.Texts())
	}
}

// TestSidePanelEmptyAndChanges: an empty column says what can be opened, and
// the 改动 tab counts the lines the task took.
func TestSidePanelEmptyAndChanges(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := demo(t, s)
	s.mu.Lock()
	v.current = "chat-report"
	s.sideOf(v).width = 620
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("右栏里还没有打开的东西") {
		t.Fatalf("the empty state is not there; texts: %v", tt.Texts())
	}
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("the empty state's 改动: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	ch := changesIn(v.tasks["chat-report"].session.Entries)
	s.mu.Unlock()
	if !tt.HasText("浏览全部文件") {
		t.Errorf("the 改动 tab does not list the changes; texts: %v", tt.Texts())
	}
	if ch.added > 0 && !tt.HasText("+") {
		t.Errorf("the 改动 tab has no line count; texts: %v", tt.Texts())
	}
}

// TestSidePanelScreens draws the column into $ALCOVE_SIDEPANEL_SCREENS (PNG,
// light and dark): its tabs, the file tree beside a file, and the context
// window.
func TestSidePanelScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SIDEPANEL_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SIDEPANEL_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1500, 820)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		s.mu.Lock()
		v.current = "chat-report"
		s.sideOf(v).width = 620
		s.mu.Unlock()
		shot("side-panel-empty")
		if err := tt.Click("改动"); err == nil {
			tt.Frame()
			shot("side-panel-changes")
		}
		openTreeFile(t, tt, "summarize.py")
		until(t, tt, s, func() bool { return s.previewOf(v) != nil })
		shot("side-panel-tabs")
		// The 改动 list with a pull request's row: one whose checks run, one
		// merged, and the row under the pointer.
		s.mu.Lock()
		tk := v.tasks["chat-report"]
		tk.meta.Worktree = &worktree.Info{Name: "wt-q3", Path: v.ws.Dir, Branch: "feat/q3", Base: "main"}
		tk.pr = prState{at: time.Now().Add(time.Hour), pr: &forge.PR{Forge: "gitea", URL: "https://gitea.test/acme/app/pulls/7",
			Number: 7, Title: "把问候加上名字", State: "open", Checks: []forge.Check{{Name: "ci / test", State: "running"}, {Name: "lint", State: "success"}}}}
		st := s.sideOf(v)
		st.tabs = nil
		st.cur = ""
		s.mu.Unlock()
		tt.Frame()
		if err := tt.Click("改动"); err == nil {
			tt.Frame()
			shot("side-panel-changes-pr")
			if r, ok := tt.Find("把问候加上名字"); ok {
				tt.Move(r.X+r.W/2, r.Y+r.H/2)
				tt.Frame()
				shot("side-panel-changes-pr-hover")
			}
			s.mu.Lock()
			tk.pr.pr.State = "merged"
			for i := range tk.pr.pr.Checks {
				tk.pr.pr.Checks[i].State = "success"
			}
			s.mu.Unlock()
			tt.Frame()
			shot("side-panel-changes-merged")
		}
		if err := tt.Click("关闭预览"); err == nil {
			tt.Frame()
			s.mu.Lock()
			s.sideOf(v).treeOn = false
			s.mu.Unlock()
			if err := tt.Click("上下文"); err == nil {
				shot("side-panel-context")
			}
		}
	}
}

// TestSidePanelChangesNamesAndBackground: the 改动 list names files, not their
// absolute paths, under the worktree's name; 后台 holds only commands still
// running, and is not a block when none is.
func TestSidePanelChangesNamesAndBackground(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-chg"}
	r.status(s, "running")
	r.user(s, "改一下")
	openPage(s, v, "chat-chg")
	s.mu.Lock()
	v.tasks["chat-chg"].meta.Worktree = &worktree.Info{Name: "wt-q3", Path: dir, Branch: "feat/q3"}
	s.mu.Unlock()
	r.tool(s, "w1", "write", `{"file_path":"`+filepath.Join(dir, "notes.md")+`","content":"x\n"}`, "ok", true)
	r.status(s, "idle")
	s.mu.Lock()
	s.sideOf(v).width = 620
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("click 改动: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("notes.md") {
		t.Fatalf("the list does not name the file; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("rail:" + filepath.Join(dir, "notes.md")); ok {
		t.Fatalf("the list is keyed by the absolute path; texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("rail:notes.md"); !ok {
		t.Fatalf("the list does not name the file; texts: %v", tt.Texts())
	}
	if !tt.HasText("wt-q3") {
		t.Errorf("the title does not name the worktree; texts: %v", tt.Texts())
	}

	// A command that ends at once is not a background task: while it runs its
	// first moment, 后台 does not count it.
	r2 := &ev{sid: "chat-bg2"}
	r2.status(s, "running")
	r2.user(s, "跑命令")
	openPage(s, v, "chat-bg2")
	r2.tool(s, "c0", "bash", `{"command":"cd . && git status"}`, "", false)
	s.mu.Lock()
	s.sideOf(v).width = 620
	base := time.Now()
	now := base
	s.clock = func() time.Time { return now }
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("no ＋ menu: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("个运行中") {
		t.Fatalf("an instant command is counted in 后台; texts: %v", tt.Texts())
	}
	// It ends at once; a command that goes on is one, once it has.
	// The command's result closes it: no second call, which would be a step
	// of its own.
	r2.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": "c0",
		"content": []map[string]string{{"type": "text", "text": "ok"}}}})
	r2.tool(s, "c1", "bash", `{"command":"sleep 30"}`, "", false)
	s.mu.Lock()
	tk := v.tasks["chat-bg2"]
	tk.stepAt = map[string]time.Time{}
	for _, e := range tk.session.Entries {
		if e.Busy() {
			tk.stepAt[e.Key] = base
		}
	}
	now = base.Add(2 * time.Second)
	s.mu.Unlock()
	tt.Frame()
	// The menu is still open, and is rebuilt each frame: it counts the command
	// now that it has run past bgMinAge.
	tt.Frame()
	if !tt.HasText("后台任务 · 1 个运行中") {
		t.Fatalf("a running command is not in 后台; texts: %v", tt.Texts())
	}
	if err := tt.Click("后台任务 · 1 个运行中"); err != nil {
		t.Fatalf("the menu item does not open 后台: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("sleep 30") {
		t.Fatalf("the 后台 tab does not list the command; texts: %v", tt.Texts())
	}

}

// TestSidePanelChangeRows: the 改动 list is rows: the worktree with its line
// counts, and the pull request by its title, its place and its state; a click
// on the row opens the request's panel.
func TestSidePanelChangeRows(t *testing.T) {
	dir := t.TempDir()
	f := &twoFailures{dir: dir}
	old := app.LookupPR
	app.LookupPR = f.lookup
	t.Cleanup(func() { app.LookupPR = old })
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-rows"}
	r.status(s, "running")
	r.user(s, "改问候")
	openPage(s, v, "chat-rows")
	s.mu.Lock()
	v.tasks["chat-rows"].meta.Worktree = &worktree.Info{Name: "wt-q3", Path: dir, Branch: "feat/greet", Base: "main"}
	s.mu.Unlock()
	r.tool(s, "c1", "write", `{"file_path":"greet.go","content":"package greet\n"}`, "ok", true)
	until(t, tt, s, func() bool { return v.tasks["chat-rows"].pr.pr != nil })
	r.status(s, "idle")
	s.mu.Lock()
	s.sideOf(v).width = 620
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("no 改动 tab: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	// The rows: the worktree, then the request.
	for _, want := range []string{"wt-q3", "acme/app #7"} {
		if !tt.HasText(want) {
			t.Errorf("the 改动 list has no %q; texts: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("acme/app #7"); err != nil {
		t.Fatalf("the pull request's row is not clickable: %v", err)
	}
	tt.Frame()
	if !tt.HasText("在 Gitea 打开") {
		t.Fatalf("the row did not open the request's panel; texts: %v", tt.Texts())
	}
	if err := tt.Click("拉取请求的检查"); err != nil {
		t.Fatalf("no checks pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("ci / test") {
		t.Fatalf("the checks did not open; texts: %v", tt.Texts())
	}
}
