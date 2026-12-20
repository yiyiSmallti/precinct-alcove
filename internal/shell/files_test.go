package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// The file tree, its changes, the search and Quick Open, as they are used.

// treeWS shows the file tree of a workspace with files, and a trash of the
// test's own.
func treeWS(t *testing.T, files map[string]string) (*Shell, *ui.Tester, *wsView, string) {
	t.Helper()
	s, tt := newShell(t)
	t.Cleanup(s.ClosePreviewServer)
	t.Cleanup(s.CloseFiles)
	bin, n := t.TempDir(), atomic.Int32{}
	s.Trash = func(p string) error { return os.Rename(p, filepath.Join(bin, fmt.Sprint(n.Add(1)))) }
	tt.SetSize(1280, 860)
	v, dir := editWS(t, s, tt, files)
	openRailFiles(t, tt)
	return s, tt, v, dir
}

// see waits for text on the screen.
func see(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	waitFor(t, tt, "「"+text+"」 on screen", func() bool { _, ok := tt.Find(text); return ok })
}

func waitFor(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		tt.Frame()
		if ok() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s; texts: %v", what, tt.Texts())
		}
	}
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	see(t, tt, label)
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
}

// menu right-clicks the item named label and chooses from its menu.
func menu(t *testing.T, tt *ui.Tester, label string, path ...string) {
	t.Helper()
	see(t, tt, label)
	if err := tt.RightClick(label); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(path...); err != nil {
		t.Fatalf("%v; menu: %v", err, tt.Menu())
	}
	tt.Frame()
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func content(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (s *Shell) locked(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func TestTreeShowsEverything(t *testing.T) {
	files := map[string]string{".env": "x"}
	for i := range 700 {
		files[fmt.Sprintf("f%d.txt", i)] = ""
	}
	deep := "d0"
	for i := 1; i < 12; i++ {
		deep += fmt.Sprintf("/d%d", i)
	}
	files[deep+"/deepest.txt"] = ""
	s, tt, _, dir := treeWS(t, files)
	see(t, tt, "f2.txt")
	s.locked(func() {
		if n := len(s.files.tree.rows); n != 701 {
			t.Errorf("%d rows, want every one of 701", n)
		}
	})
	if tt.HasText(".env") {
		t.Error("a dot file shows unasked")
	}
	click(t, tt, "显示点文件")
	see(t, tt, ".env")
	waitFor(t, tt, "saved setting", func() bool { st, _ := s.App.Settings(); return st.Files.ShowHidden })
	s.locked(func() {
		s.panels.open = map[string]bool{}
		p := dir
		for i := range 12 {
			p = filepath.Join(p, fmt.Sprintf("d%d", i))
			s.panels.open[p] = true
		}
	})
	see(t, tt, "deepest.txt")
	click(t, tt, "全部折叠")
	waitFor(t, tt, "folded tree", func() bool { return !tt.HasText("deepest.txt") })
}

func TestTreeNewRenameAndUndo(t *testing.T) {
	_, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "sub/b.txt": "b"})
	click(t, tt, "新建文件夹")
	tt.Type("new")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "folder", func() bool { return exists(filepath.Join(dir, "new")) })
	see(t, tt, "new")

	menu(t, tt, "sub", "新建文件…")
	tt.Type("b.txt")
	tt.Key(0, ui.KeyEnter)
	see(t, tt, "没能新建：这里已经有「b.txt」了")
	if content(t, filepath.Join(dir, "sub", "b.txt")) != "b" {
		t.Fatal("a new file replaced one")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	menu(t, tt, "a.txt", "重命名…")
	tt.Type("z") // over the name, its extension kept
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "renamed file", func() bool { return exists(filepath.Join(dir, "z.txt")) })
	see(t, tt, "已改名为「z.txt」")
	click(t, tt, "撤销")
	waitFor(t, tt, "old name", func() bool { return exists(filepath.Join(dir, "a.txt")) && !exists(filepath.Join(dir, "z.txt")) })
}

func TestTreeTrashAsksAndUndoes(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"d/a.txt": "a", "keep.txt": "k"})
	d := filepath.Join(dir, "d")
	item := "移到" + trashName()
	menu(t, tt, "d", item+"…")
	see(t, tt, "把「d」移到"+trashName()+"？")
	// ↵ is on 取消, and Esc gives up too.
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "closed question", func() bool { return !tt.HasText(item) })
	menu(t, tt, "d", item+"…")
	tt.Key(0, ui.KeyEscape)
	waitFor(t, tt, "closed question", func() bool { return !tt.HasText(item) })
	if !exists(d) {
		t.Fatal("deleted without a yes")
	}
	menu(t, tt, "d", item+"…")
	click(t, tt, item)
	waitFor(t, tt, "deleted folder", func() bool { return !exists(d) })
	see(t, tt, "已把「d」移到"+trashName())
	// The notice goes; ⌘Z in the tree still takes it back.
	s.locked(func() { s.commitUndo(); s.files.tree.focus = true })
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyZ)
	waitFor(t, tt, "folder put back", func() bool { return exists(filepath.Join(d, "a.txt")) })

	// What has unsaved edits is not deleted, from any task's column, even
	// when it was edited after the question.
	click(t, tt, "d")
	openTreeFile(t, tt, "a.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	menu(t, tt, "d", item+"…")
	s.locked(func() {
		s.beginEdit(v, nil)
		s.previewOf(v).edit.st.Insert("unsaved")
	})
	click(t, tt, item)
	see(t, tt, "「d」有没保存的修改，先保存或放弃再删除")
	if !exists(d) {
		t.Fatal("deleted a file with unsaved edits")
	}
}

func TestTreeFollowsMoves(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"d/a.txt": "a", "to/x.txt": "x"})
	click(t, tt, "d")
	openTreeFile(t, tt, "a.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	menu(t, tt, "d", "剪切")
	menu(t, tt, "to", "粘贴")
	moved := filepath.Join(dir, "to", "d", "a.txt")
	waitFor(t, tt, "moved folder", func() bool { return exists(moved) })
	until(t, tt, s, func() bool {
		return s.previewOf(v) != nil && s.previewOf(v).path == moved && s.sideOf(v).front().path == moved
	})
	// Deleting it closes the tab.
	menu(t, tt, "d", "移到"+trashName()+"…")
	click(t, tt, "移到"+trashName())
	until(t, tt, s, func() bool { return len(s.sideOf(v).tabs) == 0 })
}

func TestTreeCopyAndDrag(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "sub/x.txt": "x"})
	menu(t, tt, "a.txt", "创建副本")
	waitFor(t, tt, "copy", func() bool { return exists(filepath.Join(dir, "a copy.txt")) })
	until(t, tt, s, func() bool { return !s.files.busy })
	see(t, tt, "a copy.txt")
	from, _ := tt.Find("a.txt")
	to, _ := tt.Find("sub")
	tt.Press(from.X+from.W/2, from.Y+from.H/2)
	for i := range 6 {
		k := float32(i+1) / 6
		tt.Move(from.X+from.W/2, from.Y+from.H/2+(to.Y-from.Y)*k)
		tt.Frame()
	}
	tt.Release(from.X+from.W/2, to.Y+to.H/2)
	waitFor(t, tt, "dragged file", func() bool { return exists(filepath.Join(dir, "sub", "a.txt")) && !exists(filepath.Join(dir, "a.txt")) })
}

func TestTreeStaysInTheWorkspace(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "~/home.txt": "h"})
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	s.locked(func() { s.staleFiles(dir) })
	click(t, tt, "link")
	menu(t, tt, "secret.txt", "移到"+trashName()+"…")
	click(t, tt, "移到"+trashName())
	see(t, tt, "没能删除："+fileops.ErrOutside.Error())
	menu(t, tt, "link", "新建文件…")
	tt.Type("n.txt")
	tt.Key(0, ui.KeyEnter)
	see(t, tt, "没能新建："+fileops.ErrOutside.Error())
	if content(t, secret) != "s" || exists(filepath.Join(outside, "n.txt")) {
		t.Error("changed a file outside")
	}
	tt.Key(0, ui.KeyEscape)
	// A folder named ~ is only that.
	click(t, tt, "~")
	menu(t, tt, "~", "移到"+trashName()+"…")
	click(t, tt, "移到"+trashName())
	waitFor(t, tt, "deleted folder", func() bool { return !exists(filepath.Join(dir, "~")) })
}

func TestTreeReadOnly(t *testing.T) {
	s, tt, v, _ := treeWS(t, map[string]string{"a.txt": "a"})
	see(t, tt, "a.txt")
	s.locked(func() { v.ws.Owner = "@org/plugin" })
	if v.ws.OwnerName() == workspace.Personal {
		t.Fatal("still a personal workspace")
	}
	tt.Frame()
	if _, ok := tt.Find("新建文件"); ok {
		t.Error("an organization's folder offers a new file")
	}
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"重命名…", "移到" + trashName() + "…", "剪切", "粘贴", "创建副本", "新建文件…"} {
		if tt.ChooseMenuItem(item) == nil {
			t.Errorf("%s can be chosen", item)
		}
	}
	tt.CloseMenu()
	s.locked(func() { s.files.tree.sel, s.files.tree.focus = filepath.Join(v.ws.Dir, "a.txt"), true })
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	s.locked(func() {
		if s.files.tree.edit != nil || s.files.confirm != nil {
			t.Error("the keys change a read-only folder")
		}
	})
}

func TestTreeOfAnotherDevice(t *testing.T) {
	s, tt, _, _ := treeWS(t, map[string]string{"a.txt": "a"})
	see(t, tt, "a.txt")
	s.locked(func() { s.remote.activeID = "other" })
	defer s.locked(func() { s.remote.activeID = "" })
	tt.Frame()
	// This computer's files never show for another device; without a
	// connection to it, the column says so (remote_files_test.go has the
	// device's own files).
	if tt.HasText("a.txt") || !tt.HasText("还没连上这台设备") {
		t.Errorf("texts: %v", tt.Texts())
	}
}

// The folder is watched while its tree shows, and only then.
func TestTreeWatch(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a"})
	see(t, tt, "a.txt")
	s.locked(s.unwatchFiles)
	var running atomic.Int32
	change := make(chan []string)
	s.locked(func() {
		s.WatchDir = func(ctx context.Context, d string, changed func([]string)) error {
			running.Add(1)
			defer running.Add(-1)
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case dirs := <-change:
					changed(dirs)
				}
			}
		}
	})
	waitFor(t, tt, "watch", func() bool { return running.Load() == 1 })
	if err := os.WriteFile(filepath.Join(dir, "by-agent.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	change <- []string{dir}
	see(t, tt, "by-agent.txt")
	s.locked(func() { s.page = PageSettings })
	waitFor(t, tt, "stopped watch", func() bool { return running.Load() == 0 })
	s.locked(func() { s.page = pageWS + "w1" })
	waitFor(t, tt, "watch again", func() bool { return running.Load() == 1 })
	s.CloseFiles()
	waitFor(t, tt, "stopped watch at quit", func() bool { return running.Load() == 0 })
}

func TestSearchAndReplace(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "one\ntwo old\n", "sub/b.txt": "old old\n", "c.txt": "old\n", "d.txt": "old\n"})
	click(t, tt, "搜索内容")
	tt.Type("old")
	see(t, tt, "4 个文件里有 5 处")
	click(t, tt, "a.txt:2")
	a := filepath.Join(dir, "a.txt")
	until(t, tt, s, func() bool {
		return s.previewOf(v) != nil && s.previewOf(v).path == a && strings.HasSuffix(s.previewOf(v).url, "#L2")
	})
	// Open a.txt in the editor without changes, and c.txt with some.
	s.locked(func() {
		s.beginEdit(v, nil)
		if got := s.previewOf(v).edit.st.CursorPos().Line; got != 1 {
			t.Errorf("the editor opened at line %d", got+1)
		}
	})
	click(t, tt, "c.txt:1")
	c := filepath.Join(dir, "c.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == c })
	s.locked(func() {
		s.beginEdit(v, nil)
		s.previewOf(v).edit.st.Insert("mine ")
	})

	click(t, tt, "替换")
	click(t, tt, "替换为")
	tt.Type("new")
	click(t, tt, "全部替换…")
	see(t, tt, "替换 4 个文件里的 5 处？")
	tt.Key(0, ui.KeyEnter) // 取消 has the keyboard
	tt.Frame()
	if content(t, a) != "one\ntwo old\n" {
		t.Fatal("replaced without a yes")
	}
	click(t, tt, "全部替换…")
	see(t, tt, "替换 4 个文件里的 5 处？")
	d := filepath.Join(dir, "d.txt")
	if err := os.WriteFile(d, []byte("old, saved just now\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.locked(func() { s.files.confirm.run(); s.files.confirm = nil })
	until(t, tt, s, func() bool { return s.files.search.note != "" })
	if content(t, a) != "one\ntwo new\n" || content(t, filepath.Join(dir, "sub", "b.txt")) != "new new\n" {
		t.Error("not replaced:", content(t, a))
	}
	if content(t, c) != "old\n" || content(t, d) != "old, saved just now\n" {
		t.Error("overwrote what the user has:", content(t, c), content(t, d))
	}
	s.locked(func() {
		if n := s.files.search.note; !strings.Contains(n, "已替换 2 个文件里的 3 处") || !strings.Contains(n, "c.txt（有没保存的修改）") || !strings.Contains(n, "d.txt（搜索之后文件又改过）") {
			t.Error(n)
		}
		e := s.sideOf(v).previewByPath(a).edit
		if e.buf.String() != "one\ntwo new\n" || e.buf.Modified() {
			t.Errorf("the open editor has %q", e.buf.String())
		}
	})
}

func TestSearchOptionsAndFolder(t *testing.T) {
	s, tt, _, _ := treeWS(t, map[string]string{"a.txt": "Word words\n", "sub/b.md": "word\n"})
	menu(t, tt, "sub", "在这里搜索…")
	tt.Type("word")
	see(t, tt, "1 个文件里有 1 处")
	click(t, tt, "搜索整个文件夹")
	see(t, tt, "2 个文件里有 3 处")
	click(t, tt, "全词匹配")
	see(t, tt, "2 个文件里有 2 处")
	click(t, tt, "区分大小写")
	see(t, tt, "1 个文件里有 1 处")
	click(t, tt, "包含与排除")
	click(t, tt, "排除的文件")
	tt.Type("*.md")
	see(t, tt, "没有找到")
	s.locked(func() {
		s.files.search.query, s.files.search.regex = "(", true
		s.runSearch(0)
	})
	until(t, tt, s, func() bool { return strings.Contains(s.files.search.err, "正则表达式写得不对") })
}

func TestQuickOpen(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"main.go": "package main\n\nfunc start() {}\n", "sub/other.go": "package sub\n\nfunc stop() {}\n"})
	quick := func(q string) {
		t.Helper()
		tt.Key(ui.Cmd, ui.KeyP)
		tt.Frame()
		tt.Type(q)
		until(t, tt, s, func() bool { return s.files.quick.listed && !s.files.quick.running && s.files.quick.query == q })
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	at := func(name string, line int) {
		t.Helper()
		p := filepath.Join(dir, name)
		until(t, tt, s, func() bool {
			fp := s.previewOf(v)
			return !s.files.quick.open && fp != nil && fp.path == p && strings.HasSuffix(fp.url, fmt.Sprintf("#L%d", line))
		})
	}
	quick("other:3")
	at("sub/other.go", 3)
	quick("@start")
	at("main.go", 3)
	quick(":2")
	at("main.go", 2)
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	tt.Type("nothing-like-it")
	see(t, tt, "没有匹配的文件")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	s.locked(func() {
		if s.files.quick.open || s.files.quick.cancel != nil || s.files.quick.stop != nil {
			t.Error("Quick Open goes on after it closed")
		}
	})
}

func TestFileCommandsAndMenus(t *testing.T) {
	s, tt, _, _ := treeWS(t, map[string]string{"a.txt": "a"})
	var got []string
	s.locked(func() {
		for _, c := range s.commands() {
			got = append(got, c.title)
		}
	})
	if !slices.Contains(got, "打开文件…") || !slices.Contains(got, "搜索文件内容") {
		t.Error(got)
	}
	click(t, tt, "打开")
	click(t, tt, "打开文件…")
	s.locked(func() {
		if !s.files.quick.open {
			t.Error("＋ › 打开文件… opens nothing")
		}
	})
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyF)
	tt.Frame()
	s.locked(func() {
		if !s.files.search.on {
			t.Error("⌥⌘F shows no search")
		}
	})
}

func TestOpenWith(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "x\nneedle\n"})
	type opened struct {
		ed     string
		target fileops.LaunchTarget
	}
	ch := make(chan opened, 4)
	fail := atomic.Bool{}
	s.locked(func() {
		s.LaunchEditor = func(ed fileops.ExternalEditor, to fileops.LaunchTarget) error {
			ch <- opened{ed.ID, to}
			if fail.Load() {
				return errors.New("没有找到「Zed」")
			}
			return nil
		}
	})
	a := filepath.Join(dir, "a.txt")
	menu(t, tt, "a.txt", "用 VS Code 打开")
	if o := <-ch; o != (opened{"vscode", fileops.LaunchTarget{Path: a}}) {
		t.Errorf("%+v", o)
	}
	click(t, tt, "搜索内容")
	tt.Type("needle")
	see(t, tt, "a.txt:2")
	menu(t, tt, "a.txt:2", "用…打开", "Cursor")
	if o := <-ch; o != (opened{"cursor", fileops.LaunchTarget{Path: a, Line: 2}}) {
		t.Errorf("%+v", o)
	}
	// From the preview, at the line it was opened at.
	click(t, tt, "a.txt:2")
	click(t, tt, "用…打开")
	click(t, tt, "Cursor")
	if o := <-ch; o != (opened{"cursor", fileops.LaunchTarget{Path: a, Line: 2}}) {
		t.Errorf("%+v", o)
	}
	fail.Store(true)
	menu(t, tt, "a.txt:2", "用…打开", "Zed")
	<-ch
	see(t, tt, "没有找到「Zed」")
}

func TestEditorSettings(t *testing.T) {
	s, tt, _, _ := treeWS(t, map[string]string{"a.txt": ""})
	s.locked(func() { s.page, s.prefs.tab = PageSettings, tabOther })
	tt.SetSize(1280, 2400)
	click(t, tt, "用…打开")
	click(t, tt, "把 Zed 设为默认")
	click(t, tt, "移除 Cursor")
	click(t, tt, "添加编辑器")
	tt.Type("我的")
	click(t, tt, "编辑器命令")
	tt.Type("vim")
	click(t, tt, "保存编辑器")
	see(t, tt, "这是在终端里用的编辑器，不能从这里打开；请填有窗口的编辑器")
	s.locked(func() { s.files.editors.command = "my-ed {file} +{line}" })
	click(t, tt, "保存编辑器")
	waitFor(t, tt, "saved editors", func() bool {
		st, _ := s.App.Settings()
		f := st.Files
		return f.DefaultEditor == "zed" && len(f.Editors) == 3 && f.Editors[2].Command == "my-ed {file} +{line}" && f.Editors[2].Label == "我的"
	})
	see(t, tt, "没有找到")
}

func TestWatchDirHook(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip()
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got, done := make(chan []string, 64), make(chan error, 1)
	go func() { done <- WatchDir(ctx, dir, func(d []string) { got <- d }) }()
	deadline := time.After(time.Minute)
	for n, ok := 0, false; !ok; n++ {
		if err := os.WriteFile(filepath.Join(dir, "sub", fmt.Sprint(n)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case d := <-got:
			ok = len(d) > 0 && pathWithin(d[0], dir)
		case err := <-done:
			t.Fatal(err)
		case <-time.After(300 * time.Millisecond):
		case <-deadline:
			t.Fatal("a new file was not noticed")
		}
	}
	cancel()
	<-done
}

func TestTreeGitStatus(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	s, tt, _, dir := treeWS(t, map[string]string{"new.txt": ""})
	if out, err := exec.Command(git, "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	click(t, tt, "刷新文件树")
	see(t, tt, fileops.GitUntracked.Badge())
	s.locked(func() {
		if st := s.files.git.of(dir, filepath.Join(dir, "new.txt"), false); st != fileops.GitUntracked {
			t.Error(st)
		}
	})
}

// ⌘Z never takes back what was done in a workspace that is not shown.
func TestTreeUndoIsOfTheFolderShown(t *testing.T) {
	s, _, v, dir := treeWS(t, map[string]string{"a.txt": ""})
	undone := make(chan string, 2)
	kept := func(p string) *treeChange {
		return oneStep("", treeStep{to: p, ch: fileops.Change{Undo: func() error { undone <- p; return nil }}})
	}
	here, there := filepath.Join(dir, "here"), filepath.Join(t.TempDir(), "there")
	s.locked(func() {
		s.files.tree.dir = dir
		s.files.history = []*treeChange{kept(here), kept(there)}
		s.undoFile(v)
	})
	if p := <-undone; p != here {
		t.Error("took back", p)
	}
}

// A plugin's page has its file by the old name, so its tab closes as the file
// moves, and the tabs around it stay.
func TestTreeMovesFileOfPlugin(t *testing.T) {
	for _, state := range []string{"shown", "starting"} {
		t.Run(state, func(t *testing.T) {
			s, tt, v, dir := treeWS(t, map[string]string{"d/a.docx": "PK", "d/b.txt": "b", "to/x.txt": "x"})
			wait := make(chan struct{})
			if state == "shown" {
				close(wait)
			}
			ended := make(chan struct{})
			s.locked(func() {
				s.Previews = func(_, path string) bool { return filepath.Ext(path) == ".docx" }
				s.OpenPreview = func(context.Context, string, string) (string, error) {
					defer close(ended)
					<-wait
					return "https://plugin.test/doc", nil
				}
			})
			click(t, tt, "d")
			openTreeFile(t, tt, "a.docx")
			until(t, tt, s, func() bool {
				fp := s.previewOf(v)
				return fp != nil && fp.starting == (state == "starting") && fp.plugin == (state == "shown")
			})
			click(t, tt, "b.txt")
			b := filepath.Join(dir, "d", "b.txt")
			until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == b })
			s.locked(func() {
				// Another after it, the last to be gone through.
				s.sideOf(v).open(sideTab{kind: tabChanges, id: "changes"})
			})
			menu(t, tt, "d", "剪切")
			menu(t, tt, "to", "粘贴")
			moved := filepath.Join(dir, "to", "d", "b.txt")
			until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == moved })
			if state == "starting" {
				close(wait) // the page comes up for a file that is elsewhere
			}
			<-ended
			s.post(func() {})
			for range 20 {
				tt.Frame()
				time.Sleep(5 * time.Millisecond)
			}
			s.locked(func() {
				st := s.sideOf(v)
				if len(st.tabs) != 2 || st.tabs[0].path != moved || st.tabs[1].id != "changes" || len(st.previews) != 1 {
					t.Errorf("tabs %+v, previews %v", st.tabs, st.previews)
				}
			})
		})
	}
}

// Answering for unsaved changes goes on to the line that was asked for.
func TestUnsavedKeepsTheLine(t *testing.T) {
	for _, answer := range []string{"保存并继续", "放弃修改"} {
		t.Run(answer, func(t *testing.T) {
			s, tt, v, dir := treeWS(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n\n\nfunc B() {}\n"})
			a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")
			// b.go has a tab already the second time.
			for _, line := range []int{4, 2} {
				s.locked(func() { s.openAt(v, a, 0) })
				until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == a })
				s.locked(func() {
					if e := s.previewOf(v).edit; e != nil && e.next != nil {
						t.Error("the tab still asks")
					}
				})
				if s.previewOf(v).edit == nil { // 放弃修改 ends the edit
					click(t, tt, "编辑")
				}
				s.locked(func() { s.previewOf(v).edit.st.Insert("// edited\n") })
				s.locked(func() { s.openAt(v, b, line) })
				click(t, tt, answer)
				until(t, tt, s, func() bool {
					fp := s.previewOf(v)
					return fp != nil && fp.path == b && fp.line == line && strings.HasSuffix(fp.url, fmt.Sprintf("#L%d", line))
				})
			}
			if edited := strings.Contains(content(t, a), "edited"); edited != (answer == "保存并继续") {
				t.Errorf("a.go: %q", content(t, a))
			}
		})
	}
}

// The line goes along to a plugin, and to the built-in preview where no plugin
// takes the file after all; opening it again without one starts at the top.
func TestPluginPreviewKeepsTheLine(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.docx": "PK"})
	a := filepath.Join(dir, "a.docx")
	plugin, none := atomic.Bool{}, atomic.Bool{}
	plugin.Store(true)
	s.locked(func() {
		s.Previews = func(string, string) bool { return plugin.Load() }
		s.OpenPreview = func(context.Context, string, string) (string, error) {
			if none.Load() {
				return "", nil
			}
			return "https://plugin.test/doc", nil
		}
	})
	s.locked(func() { s.openAt(v, a, 3) })
	until(t, tt, s, func() bool { fp := s.previewOf(v); return fp != nil && fp.plugin && fp.line == 3 })
	plugin.Store(false)
	s.openPath(v.ws.ID, a)
	until(t, tt, s, func() bool {
		fp := s.previewOf(v)
		return fp != nil && !fp.plugin && fp.line == 0 && !strings.Contains(fp.url, "#L")
	})
	s.locked(func() { s.sideOf(v).closeTab(fileTabID(a)) })
	plugin.Store(true)
	none.Store(true)
	s.locked(func() { s.openAt(v, a, 5) })
	until(t, tt, s, func() bool {
		fp := s.previewOf(v)
		return fp != nil && !fp.plugin && !fp.starting && strings.HasSuffix(fp.url, "#L5")
	})
}

// Beside the tree the editor is narrow: its buttons and the answers to its
// questions are still whole, and inside it.
func TestEditButtonsFitBesideTheTree(t *testing.T) {
	for _, name := range []string{"a.go", "a.ts", "a_rather_long_file_name.json"} {
		t.Run(name, func(t *testing.T) {
			s, tt, v, dir := treeWS(t, map[string]string{name: "x\n", "b.go": "b\n"})
			s.locked(func() { s.openAt(v, filepath.Join(dir, name), 0) })
			click(t, tt, "编辑")
			s.locked(func() {
				e := s.previewOf(v).edit
				e.st.Insert("edited\n")
				e.conflict = true
				s.openAt(v, filepath.Join(dir, "b.go"), 0)
			})
			for _, w := range []int{1280, 1500, 1800} {
				tt.SetSize(w, 860)
				tt.Frame()
				pane, ok := tt.Find("Code editor")
				if !ok {
					t.Fatal("no editor; texts:", tt.Texts())
				}
				for _, label := range []string{"保存", "完成", "重新载入", "覆盖", "保存并继续", "放弃修改", "取消"} {
					r, ok := tt.Find(label)
					// A two-character button is about 40 wide.
					if !ok || r.W < 36 || r.X < pane.X || r.X+r.W > pane.X+pane.W || r.Y+r.H > pane.Y {
						t.Errorf("at %d: %s is at %v, the editor at %v", w, label, r, pane)
					}
				}
			}
		})
	}
}

// A save that fails goes no further: the tab stays, with the changes and the
// question, until it can be saved.
func TestUnsavedStaysWhenSaveFails(t *testing.T) {
	for _, next := range []string{"close", "open"} {
		t.Run(next, func(t *testing.T) {
			s, tt, v, dir := treeWS(t, map[string]string{"d/a.go": "package a\n", "b.go": "package b\n"})
			d, a, b := filepath.Join(dir, "d"), filepath.Join(dir, "d", "a.go"), filepath.Join(dir, "b.go")
			s.locked(func() { s.openAt(v, a, 0) })
			click(t, tt, "编辑")
			s.locked(func() { s.previewOf(v).edit.st.Insert("// edited\n") })
			// With its folder gone, there is nowhere to write it.
			away := filepath.Join(t.TempDir(), "d")
			if err := os.Rename(d, away); err != nil {
				t.Fatal(err)
			}
			if next == "close" {
				click(t, tt, "关闭「a.go」")
			} else {
				s.locked(func() { s.openAt(v, b, 0) })
			}
			click(t, tt, "保存并继续")
			s.locked(func() {
				fp := s.previewOf(v)
				if fp == nil || fp.path != a || fp.edit == nil || !strings.Contains(fp.edit.buf.String(), "edited") {
					t.Fatalf("the changes are gone: %+v", fp)
				}
				if !fp.edit.gone || fp.edit.next == nil {
					t.Errorf("it does not say why, or what waits on it: gone %v, notice %q", fp.edit.gone, s.notice)
				}
			})
			if err := os.Rename(away, d); err != nil {
				t.Fatal(err)
			}
			click(t, tt, "保存并继续")
			until(t, tt, s, func() bool {
				fp := s.previewOf(v)
				return next == "close" && fp == nil || next == "open" && fp != nil && fp.path == b
			})
			if !strings.Contains(content(t, a), "edited") {
				t.Errorf("a.go: %q", content(t, a))
			}
		})
	}
}

// A split's 文件 tab has the whole tree, opens files beside it, and has their
// pages follow a move; while the side column has the tree, it is a plain one.
func TestTreeInASplit(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "one\ntwo\n"})
	s.locked(func() {
		s.sideOf(v).hide()
		s.deskStart(v, tabs.Right)
		l := v.desk.layout
		l.Open(l.Group(l.Focus), tabs.Tab{Kind: tabs.Tree})
		v.desk.dirty = true
	})
	see(t, tt, "新建文件夹")
	see(t, tt, "a.txt")
	page := func(name string) bool {
		g, _ := v.desk.layout.Find(tabs.Tab{Kind: tabs.File, Resource: name}.Key())
		return g != nil
	}
	s.locked(func() { s.openPicked(v, filepath.Join(dir, "a.txt"), 2) })
	until(t, tt, s, func() bool { return page("a.txt") })
	if err := os.Rename(filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	s.locked(func() { s.pathMoved(filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")) })
	until(t, tt, s, func() bool { return page("b.txt") && !page("a.txt") })
	s.locked(func() { s.pathGone(filepath.Join(dir, "b.txt")) })
	until(t, tt, s, func() bool { return !page("b.txt") })

	s.locked(func() {
		l := v.desk.layout
		g, _ := l.Find(tabs.Tab{Kind: tabs.Tree}.Key())
		l.Select(g, tabs.Tab{Kind: tabs.Tree}.Key())
	})
	see(t, tt, "新建文件夹")
	s.locked(func() { s.openSearch() }) // the side column's tree
	waitFor(t, tt, "plain tree in the split", func() bool { return s.files.sideOn && s.files.desk == nil })
	see(t, tt, "b.txt")
}

// A file being edited is saved at its new place once it was renamed.
func TestEditFollowsRename(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "a\n"})
	click(t, tt, "a.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	click(t, tt, "编辑")
	until(t, tt, s, func() bool { return s.previewOf(v).edit != nil })
	s.locked(func() { s.beginRename(filepath.Join(dir, "a.txt")) })
	tt.Frame()
	tt.Frame()
	tt.Type("z")
	tt.Key(0, ui.KeyEnter)
	moved := filepath.Join(dir, "z.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil && s.previewOf(v).path == moved })
	s.locked(func() {
		fp := s.previewOf(v)
		fp.edit.st.Insert("more ")
		s.saveFile(v, fp, saveAsk{})
	})
	until(t, tt, s, func() bool { return !s.previewOf(v).edit.dirty() })
	if got := content(t, moved); !strings.Contains(got, "more") || exists(filepath.Join(dir, "a.txt")) {
		t.Errorf("saved %q", got)
	}
}
