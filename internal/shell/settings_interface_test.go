package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// changeInterface changes the settings as the page does, without a click.
func changeInterface(s *Shell, change func(*app.InterfaceOptions)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setInterface(change)
}

func lookSettings(t *testing.T, s *Shell, tt *ui.Tester) {
	t.Helper()
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	s.prefs.tab = tabLook
	s.prefs.open = map[string]bool{"look:nav": true, "look:confirm": true}
	s.mu.Unlock()
	tt.SetSize(1280, 4000)
	tt.Frame()
	tt.Frame()
}

func TestInterfaceSettingsSavedAndReopened(t *testing.T) {
	s, tt := newShell(t)
	var applied []app.WindowPresence
	s.mu.Lock()
	s.ApplyPresence = func(p app.WindowPresence) { applied = append(applied, p) }
	s.mu.Unlock()
	lookSettings(t, s, tt)
	// Its switch is named as the row is, and a click by name finds the row.
	flipSwitch(t, s, tt, "打开任务时展开右栏")
	for _, name := range []string{
		"侧栏宽度 宽", "任务条目 详细", "标签切换顺序 标签位置", "额度显示为 剩余",
		"显示入口 Issue", "显示入口 技能", "关闭窗口时 退出 Alcove", "应用图标 蓝色",
		"先询问 移除任务", "先询问 删除自动化", "显示被 Git 忽略的文件",
	} {
		if err := tt.Click(name); err != nil {
			t.Fatal(name, err)
		}
		tt.Frame()
	}
	want := app.InterfaceOptions{
		HiddenNav: []string{PageIssues, pageSkills}, SidebarWidth: sidebarWide, TaskDetail: true, SideOpen: true, TabsInOrder: true,
		UsageLeft: true, CloseQuits: true, AppIcon: "blue",
		Confirm: app.ConfirmOptions{AskRemoveTask: true, SkipDeleteAutomation: true},
	}
	same := func(o app.InterfaceOptions) bool {
		return slices.Equal(o.HiddenNav, want.HiddenNav) && o.SidebarWidth == want.SidebarWidth && o.TaskDetail && o.SideOpen && o.TabsInOrder &&
			o.UsageLeft && o.Presence() == want.Presence() && o.Confirm == want.Confirm
	}
	s.saves.pending.Wait()
	if st, err := s.App.Settings(); err != nil || !same(st.Interface) || !st.Files.HideIgnored {
		t.Fatalf("saved: %+v %+v, %v", st.Interface, st.Files, err)
	}
	// Read again from the file, as after opening Alcove again.
	s.mu.Lock()
	s.settings, applied = app.Settings{}, nil
	s.mu.Unlock()
	s.reload()
	until(t, tt, s, func() bool {
		return same(s.settings.Interface) && s.sidebarWidth() == 320 && len(applied) > 0 && applied[len(applied)-1] == want.Presence()
	})
	tt.Frame()
	if err := tt.Click("恢复默认询问"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		return err == nil && st.Interface.Confirm == app.ConfirmOptions{} && len(st.Interface.HiddenNav) == 2
	})
}

func TestHiddenNavStaysInPalette(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	w, err := s.App.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.page, s.curWS = PageTasks, w.ID
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	boardClick(t, tt, "更多页面")
	for _, label := range []string{"自动化", "Issue", "技能", "反馈", "历史"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s is not in 更多页面 by default", label)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	s.mu.Lock()
	entries := s.navEntries()
	s.mu.Unlock()
	changeInterface(s, func(o *app.InterfaceOptions) {
		o.HiddenNav = nil
		for _, e := range entries {
			o.HiddenNav = append(o.HiddenNav, e.key)
		}
	})
	s.mu.Lock()
	s.page = pageBotImport // a page none of the entries names
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	boardClick(t, tt, "更多页面")
	for _, label := range []string{"Issue", "自动化", "技能", "反馈", "历史", "看板", "成果"} {
		if _, ok := tt.Find(label); ok {
			t.Errorf("%s still shows", label)
		}
	}
	s.mu.Lock()
	have := map[string]command{}
	for _, cmd := range s.commands() {
		have[cmd.key] = cmd
	}
	for key, page := range map[string]string{
		navBoard: PageTasks, navAutomations: PageAutomations, PageIssues: PageIssues, "settings-plugins": PagePlugins,
		"skills": pageSkills, "mcp": pageMCP, "artifacts": PageArtifacts,
	} {
		if have[key].run == nil {
			t.Errorf("the palette has no %s", key)
			continue
		}
		have[key].run()
		if s.page != page {
			t.Errorf("%s opened %s", key, s.page)
		}
	}
	for _, key := range []string{navHistory, navFeedback} {
		if have[key].run == nil {
			t.Errorf("the palette has no %s", key)
		}
	}
	s.page = pageBotImport
	s.mu.Unlock()
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != PageTasks {
		t.Fatalf("the shortcut opened %s", s.page)
	}
}

func TestSidebarWidthAndDetail(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1540, 960)
	w, err := s.App.CreateWorkspace(context.Background(), "项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.App.Tasks.Put(w.ID, tasks.Task{ID: "chat-b", Title: "任务乙", CreatedAt: time.Now(), UpdatedAt: time.Now(), Worktree: &worktree.Info{Branch: "alcove/side"}}); err != nil {
		t.Fatal(err)
	}
	s.reload()
	withAssistant(s)
	s.mu.Lock()
	s.page = pageBotImport // not the board, which names the task too
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	// A bot's row spans the sidebar less its padding.
	new, row := deskRect(t, tt, s.agentName()), deskRect(t, tt, "任务乙")
	if new.W != sideW-17 || tt.HasText("alcove/side") {
		t.Fatalf("default: %v", new)
	}
	changeInterface(s, func(o *app.InterfaceOptions) { o.SidebarWidth, o.TaskDetail = sidebarNarrow, true })
	s.saves.pending.Wait()
	withAssistant(s)
	tt.Frame()
	tt.Frame()
	if got := deskRect(t, tt, s.agentName()); got.W != 224-17 {
		t.Fatalf("narrow: %v", got)
	}
	if got := deskRect(t, tt, "任务乙"); got.H != row.H+16 {
		t.Fatalf("detailed row: %v, was %v", got, row)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "alcove/side") {
		t.Fatalf("no branch in %v", tt.Texts())
	}
}

func TestSideOpensWhenAsked(t *testing.T) {
	s, v, tt := testDesk(t)
	tt.Frame()
	tt.Frame()
	s.mu.Lock()
	if s.sideShown(v) {
		t.Error("open by default")
	}
	s.setInterface(func(o *app.InterfaceOptions) { o.SideOpen = true })
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	s.mu.Lock()
	if !s.sideShown(v) {
		t.Error("did not open")
	}
	// Folded by hand it stays so.
	s.sideOf(v).hide()
	s.openTask(v, "chat-a")
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sideShown(v) {
		t.Error("opened again after it was folded")
	}
}

func TestTabsInOrder(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	s.openTask(v, "chat-b")
	v.desk.layout.Open(v.desk.layout.Root, tabs.Tab{Kind: tabs.Changes, TaskID: "chat-b"})
	v.desk.dirty = true
	s.setInterface(func(o *app.InterfaceOptions) { o.TabsInOrder = true })
	s.mu.Unlock()
	tt.Frame()
	for i, want := range []string{"chat-a", "chat-b"} {
		tt.Key(ui.Ctrl, ui.KeyTab)
		tt.Frame()
		if got := v.desk.selected(); got.Kind != tabs.Task || got.TaskID != want {
			t.Fatalf("step %d: %+v", i, got)
		}
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Frame()
	if got := v.desk.selected(); got.TaskID != "chat-a" {
		t.Fatalf("back: %+v", got)
	}
}

func TestPinnedTabAsks(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	s.openTask(v, "chat-b")
	v.desk.layout.Root.Tabs[1].Pinned = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	count := func() int { return len(v.desk.layout.Root.Tabs) }
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			tt.Frame()
		}
	}
	click("关闭标签「任务乙」")
	if count() != 2 || !tt.HasText("关闭固定的标签？") {
		t.Fatal("a pinned tab closed without asking")
	}
	click("取消")
	if count() != 2 || s.ask != nil {
		t.Fatal("cancel closed it")
	}
	click("关闭标签「任务乙」")
	click("不再询问（可在「设置 › 外观」里恢复）")
	s.mu.Lock()
	q := s.ask // 关闭 is also the name of other buttons of the window
	s.setInterface(func(o *app.InterfaceOptions) { q.quiet(&o.Confirm) })
	q.run()
	never := q.never
	s.ask = nil
	s.mu.Unlock()
	tt.Frame()
	if !never || count() != 1 || !s.confirms().SkipPinnedTab {
		t.Fatalf("never=%v tabs=%d", never, count())
	}
	s.mu.Lock()
	v.desk.layout.Reopen()
	v.desk.dirty = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if count() != 2 || !v.desk.layout.Root.Tabs[1].Pinned {
		t.Fatal("not back as a pinned tab")
	}
	click("关闭标签「任务乙」")
	if count() != 1 || s.ask != nil {
		t.Fatal("asked again")
	}
}

func TestRemoveTaskAndWorkspaceAsk(t *testing.T) {
	s, v, tt := testDesk(t)
	t.Cleanup(s.saves.pending.Wait) // the settings are still being written
	s.mu.Lock()
	a, b := v.tasks["chat-a"], v.tasks["chat-b"]
	s.askRemoveTask(v, a)
	if s.ask != nil || v.tasks["chat-a"] != nil || s.pendingUndo == nil {
		t.Fatal("by default a task goes at once, with an undo")
	}
	s.setInterface(func(o *app.InterfaceOptions) { o.Confirm.AskRemoveTask, o.Confirm.AskRemoveWorkspace = true, true })
	s.askRemoveTask(v, b)
	if s.ask == nil || v.tasks["chat-b"] == nil {
		t.Fatal("did not ask")
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("不再询问（可在「设置 › 外观」里恢复）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	if v.tasks["chat-b"] != nil || s.confirms().AskRemoveTask || !s.confirms().AskRemoveWorkspace {
		t.Fatalf("after 移除: %+v", s.confirms())
	}
	s.askRemoveWorkspace(v)
	if s.ask == nil || s.hiddenWS["w"] {
		t.Fatal("the workspace did not ask")
	}
	s.ask.run()
	if !s.hiddenWS["w"] {
		t.Fatal("the workspace is still there")
	}
	s.mu.Unlock()
	// The removed tasks are deleted in the background.
	until(t, tt, s, func() bool { return len(s.hiddenTasks) == 0 })
}

// A copy with nothing to lose goes without the review when asked so; one with
// a local file still asks.
func TestCleanCopySkipsReview(t *testing.T) {
	s, tt := newShell(t)
	dir, err := worktree.CreateProject(context.Background(), t.TempDir(), "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.App.CreateWorkspace(context.Background(), "项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, id := range []string{"chat-clean", "chat-dirty"} {
		wt, err := s.App.PrepareWorktree(w, id)
		if err != nil {
			t.Fatal(err)
		}
		paths[id] = wt.Path
		if err = s.App.Tasks.Put(w.ID, tasks.Task{ID: id, Title: id, CreatedAt: time.Now(), UpdatedAt: time.Now(), Worktree: wt}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(paths["chat-dirty"], "draft.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.reload()
	offSettings(s)
	until(t, tt, s, func() bool { v := s.view(w.ID); return v != nil && len(v.tasks) == 2 })
	changeInterface(s, func(o *app.InterfaceOptions) { o.Confirm.SkipCleanCopy = true })
	s.mu.Lock()
	v := s.view(w.ID)
	s.askRemoveTask(v, v.tasks["chat-clean"])
	s.mu.Unlock()
	until(t, tt, s, func() bool { return v.tasks["chat-clean"] == nil && s.pendingUndo != nil })
	s.mu.Lock()
	s.askRemoveTask(v, v.tasks["chat-dirty"])
	s.mu.Unlock()
	until(t, tt, s, func() bool { return s.space.sheet != nil && s.space.sheet.page == spaceRemove && !s.space.sheet.busy })
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("确认移除") || v.tasks["chat-dirty"] == nil {
		t.Fatalf("a copy with a local file went without asking: %v", tt.Texts())
	}
	if _, ok := tt.Find("不再询问（可在「设置 › 外观」里恢复）"); ok {
		t.Fatal("offers not to ask about files that would be lost")
	}
}

func TestDeleteArtifactWithoutAsking(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	tt.Frame()
	offSettings(s)
	a, _, err := s.App.ArchiveArtifact(artifacts.AddInput{WorkspaceID: "w1", SourceKey: "one", Title: "报告", Kind: artifacts.KindHTML, Content: []byte("<p>x</p>")})
	if err != nil {
		t.Fatal(err)
	}
	changeInterface(s, func(o *app.InterfaceOptions) { o.Confirm.SkipDeleteArtifact = true })
	s.openArtifacts()
	until(t, tt, s, func() bool { return s.artifacts.loaded && s.artifacts.cfgLoaded })
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		_, ok, _ := s.App.Artifacts.Get(a.ID)
		return !ok && !s.artifacts.deleteBusy
	})
}

func TestDeleteAutomationAsks(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1200)
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })
	add := func() {
		t.Helper()
		if err := tt.Click("新建"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		s.mu.Lock()
		s.autos.editing.prompt = "检查"
		s.mu.Unlock()
		tt.Frame()
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, func() bool { return s.autos.editing == nil && len(s.autos.list) == 1 })
		s.mu.Lock()
		s.editAutomation(s.autos.list[0])
		s.mu.Unlock()
		tt.Frame()
		tt.Frame()
		if err := tt.Click("删除这条自动化"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	add()
	if !tt.HasText("删除这条自动化？") {
		t.Fatal("did not ask")
	}
	s.mu.Lock()
	q := s.ask
	s.ask = nil
	q.run()
	s.mu.Unlock()
	gone := func() bool { return s.autos.editing == nil && !s.autos.loading && len(s.autos.list) == 0 }
	until(t, tt, s, gone)
	changeInterface(s, func(o *app.InterfaceOptions) { o.Confirm.SkipDeleteAutomation = true })
	tt.Frame()
	add()
	until(t, tt, s, gone)
}

func TestHideIgnoredFiles(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	s, tt, _, dir := treeWS(t, map[string]string{"kept.txt": "", "built.log": "", ".gitignore": "*.log\n"})
	if out, err := exec.Command(git, "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	click(t, tt, "刷新文件树")
	see(t, tt, "built.log")
	until(t, tt, s, func() bool {
		return s.files.git.of(dir, filepath.Join(dir, "built.log"), false) == fileops.GitIgnored
	})
	s.mu.Lock()
	s.settings.Files.HideIgnored = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("built.log"); ok {
		t.Fatal("an ignored file still shows")
	}
	if _, ok := tt.Find("kept.txt"); !ok {
		t.Fatal("a kept file is gone")
	}
}

func TestUsageLeft(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	id := cliusage.SystemAccount(cliusage.Claude).ID
	s.cli.readings = map[string]cliusage.Reading{id: {Windows: []cliusage.Window{{Label: "5 小时", Used: 30}}}}
	if label, tip := s.quotaSummary(); !strings.Contains(label, "30%") || !strings.Contains(tip, "已用 30.0%") {
		t.Fatal(label, tip)
	}
	s.setInterface(func(o *app.InterfaceOptions) { o.UsageLeft = true })
	if label, tip := s.quotaSummary(); !strings.Contains(label, "剩 70%") || !strings.Contains(tip, "剩余 70.0%") {
		t.Fatal(label, tip)
	}
}

// The interface settings are this computer's also while the window shows
// another device.
func TestInterfaceSettingsStayLocal(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	s.remote.activeID = "other"
	s.remote.local = &localSnapshot{settings: s.settings}
	s.settings = app.Settings{Interface: app.InterfaceOptions{SidebarWidth: sidebarWide}}
	s.setInterface(func(o *app.InterfaceOptions) { o.TaskDetail = true })
	if !s.isRemote() || s.sidebarWidth() != sideW || !s.deviceSettings().Interface.TaskDetail || s.settings.Interface.TaskDetail {
		t.Error("the other device's settings were used")
	}
	s.mu.Unlock()
	s.saves.pending.Wait()
	if st, err := s.App.Settings(); err != nil || !st.Interface.TaskDetail {
		t.Fatal("not saved here", err)
	}
}

func TestEndSessionAsks(t *testing.T) {
	ended := 0
	s := &Shell{App: &app.App{}}
	pal := lookFor(app.Appearance{}, false).pal
	tt := ui.NewTester(func(c *ui.Context) {
		s.processRow(c, &pal, "x", "会话", "项目", 0, app.Sample{}, func() { ended++ })
	}, 600, 200)
	tt.Frame()
	if err := tt.Click("结束"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ended != 0 || !tt.HasText("确认结束") {
		t.Fatal("did not ask", tt.Texts())
	}
	s.cli.confirm = ""
	s.settings.Interface.Confirm.SkipEndSession = true
	tt.Frame()
	if err := tt.Click("结束"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ended != 1 {
		t.Fatal("asked again")
	}
}
