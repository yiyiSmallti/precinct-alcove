package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func testDesk(t *testing.T) (*Shell, *wsView, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	tt.SetSize(1540, 960)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = []workspace.Workspace{{ID: "w", Name: "测试", Dir: t.TempDir(), Profile: "ws-w", Owner: "personal"}}
	v := s.view("w")
	s.addTask(v, tasks.Task{ID: "chat-a", Title: "任务甲", Runtime: "index"})
	s.addTask(v, tasks.Task{ID: "chat-b", Title: "任务乙", Runtime: "index"})
	s.openTask(v, "chat-a")
	return s, v, tt
}

func deskRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok || r.W <= 0 || r.H <= 0 {
		t.Fatalf("no %s (%v) in %v", name, r, tt.Texts())
	}
	return r
}

func TestDeskSplitMoveRestore(t *testing.T) {
	s, v, tt := testDesk(t)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("分屏与标签"); ok {
		t.Fatal("changed default")
	}
	if err := tt.RightClick("显示右栏"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("左右分屏"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	tt.Frame()
	tt.Frame()
	empty := deskRect(t, tt, "打开标签")
	a := deskRect(t, tt, "关闭标签「任务甲」")
	if empty.X-a.X < 400 {
		t.Fatalf("not side by side: %+v %+v", a, empty)
	}
	s.mu.Lock()
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	b := deskRect(t, tt, "关闭标签「任务乙」")
	if b.X-a.X < 400 {
		t.Fatalf("task not in right group %+v %+v", a, b)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if v.current != "chat-a" {
		t.Fatalf("recent tab: %q", v.current)
	}
	if err := tt.Click("关闭标签「任务乙」"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if v.desk.layout.Root.First != nil || v.tasks["chat-b"] == nil {
		t.Fatal("close did not collapse or removed task")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	tt.Frame()
	b = deskRect(t, tt, "关闭标签「任务乙」")
	if b.X-a.X > 300 {
		t.Fatal("did not restore to remaining group")
	}
	if err := tt.Click("分屏与标签"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("上下分屏"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	tt.Frame()
	tt.Frame()
	bottom := deskRect(t, tt, "打开标签")
	if bottom.Y < 450 {
		t.Fatalf("not vertical %+v", bottom)
	}
	// Drag the second tab by the text immediately to the left of the close.
	tt.Press(b.X-16, b.Y+b.H/2)
	tt.Move(b.X-16, b.Y+60)
	tt.Frame()
	tt.Move(bottom.X, bottom.Y)
	tt.Frame()
	tt.Release(bottom.X, bottom.Y)
	tt.Frame()
	tt.Frame()
	if got := deskRect(t, tt, "关闭标签「任务乙」"); got.Y < 400 {
		t.Fatalf("drag failed %+v", got)
	}
	s.mu.Lock()
	v.desk = workspaceDesk{}
	v.current = ""
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if got := deskRect(t, tt, "关闭标签「任务乙」"); got.Y < 400 || v.current != "chat-b" {
		t.Fatalf("restore failed %+v %q", got, v.current)
	}
}

func TestDeskFilesAndPopout(t *testing.T) {
	s, v, tt := testDesk(t)
	dir := v.ws.Dir
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("package a"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := deskFilePath(dir, "a.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := deskFilePath(dir, "../a.go"); err == nil {
		t.Fatal("outside path")
	}
	if os.Symlink(t.TempDir(), filepath.Join(dir, "link")) == nil {
		if _, err := deskFilePath(dir, filepath.Join("link", "outside")); err == nil {
			t.Fatal("symlink escape")
		}
	}
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	d := &v.desk
	a := deskTask("chat-a")
	w := &deskWindow{tab: a, group: d.layout.Focus}
	d.windows = map[string]*deskWindow{a.Key(): w}
	d.layout.Close(a.Key(), false)
	if d.snapshot().Root.Selected() == nil || d.layout.Root.Selected() != nil {
		t.Fatal("lost or duplicated detached tab")
	}
	s.returnDesk(v, w)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	deskRect(t, tt, "关闭标签「任务甲」")
}

func chooseDeskItem(t *testing.T, tt *ui.Tester, button string, path ...string) {
	t.Helper()
	if err := tt.Click(button); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if err := tt.ChooseMenuItem(path...); err != nil {
		t.Fatal(err, tt.Menu())
	}
	tt.Frame()
	tt.Frame()
}

func TestDeskResizeRenameAndZoom(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	chooseDeskItem(t, tt, "分屏与标签", "标签颜色", "绿色")
	chooseDeskItem(t, tt, "分屏与标签", "重命名标签")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("调试")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	deskRect(t, tt, "关闭标签「调试」")
	if v.desk.selected().Color != 2 || v.tasks["chat-a"].meta.Title != "任务甲" {
		t.Fatal("incorrect metadata")
	}
	chooseDeskItem(t, tt, "分屏与标签", "左右分屏")
	edge := deskRect(t, tt, "拖动调整分栏，双击均分")
	x, y := edge.X+edge.W/2, edge.Y+edge.H/2
	tt.Press(x, y)
	tt.Move(x+120, y)
	tt.Frame()
	tt.Release(x+120, y)
	tt.Frame()
	tt.Frame()
	s.saves.pending.Wait() // layout writes now run in the background
	saved, err := tabs.Load(v.desk.path)
	if err != nil || saved.Root.Ratio <= .55 {
		t.Fatalf("did not save drag %v %+v live %v", err, saved.Root, v.desk.layout.Root.Ratio)
	}
	chooseDeskItem(t, tt, "分屏与标签", "均分所有分栏")
	if v.desk.layout.Root.Ratio != .5 {
		t.Fatal("equalize")
	}
	chooseDeskItem(t, tt, "分屏与标签", "放大分栏")
	if _, ok := tt.Find("拖动调整分栏，双击均分"); ok {
		t.Fatal("divider visible when zoomed")
	}
	chooseDeskItem(t, tt, "分屏与标签", "还原分栏")
	deskRect(t, tt, "拖动调整分栏，双击均分")
	chooseDeskItem(t, tt, "分屏与标签", "返回默认单栏")
	if v.desk.layout != nil {
		t.Fatal("still active")
	}
}

func TestDeskPromoteSideTab(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	st := s.sideOf(v)
	st.tab(sideTab{kind: tabChanges, id: "changes"})
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if err := tt.RightClick("改动"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if err := tt.ChooseMenuItem("移至右侧分栏"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	tt.Frame()
	tt.Frame()
	deskRect(t, tt, "关闭标签「改动」")
	if st.find("changes") != nil || v.desk.layout.Root.Second.Selected().TaskID != "chat-a" {
		t.Fatal("wrong owner")
	}
}

func TestDeskReorderAndHeldCtrl(t *testing.T) {
	s, v, tt := testDesk(t)
	s.mu.Lock()
	s.deskStart(v, tabs.Center)
	s.openTask(v, "chat-b")
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	a := deskRect(t, tt, "关闭标签「任务甲」")
	b := deskRect(t, tt, "关闭标签「任务乙」")
	y := a.Y + a.H/2
	tt.Press(b.X-16, y)
	tt.Move(b.X-32, y)
	tt.Frame()
	tt.Move(a.X-48, y)
	tt.Frame()
	tt.Release(a.X-48, y)
	tt.Frame()
	tt.Frame()
	if v.desk.layout.Root.Tabs[0].TaskID != "chat-b" {
		t.Fatalf("drag reorder: %+v", v.desk.layout.Root.Tabs)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := &v.desk
	l := d.layout
	l.Open(l.Root, tabs.Tab{Kind: tabs.Changes, TaskID: "chat-b"})
	d.cycleRecent(1)
	d.cycleRecent(1)
	if d.selected().TaskID != "chat-a" || d.acceptsUnowned("chat-b") || !d.acceptsUnowned("chat-a") {
		t.Fatalf("wrong focus after cycling %+v", d.selected())
	}
	d.cycleRecent(-1)
	if d.selected().TaskID != "chat-b" || d.selected().Kind != tabs.Task {
		t.Fatal("reverse cycle")
	}
}
