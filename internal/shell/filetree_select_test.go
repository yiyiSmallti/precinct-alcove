package shell

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Choosing several items of the tree, what is done to them together, and
// taking back a replacement.

func clickWith(t *testing.T, tt *ui.Tester, mods ui.Modifiers, label string) {
	t.Helper()
	see(t, tt, label)
	if err := tt.ClickWith(mods, label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
}

// wantChosen checks what is chosen, by paths from dir.
func wantChosen(t *testing.T, s *Shell, dir string, want ...string) {
	t.Helper()
	s.locked(func() {
		var got []string
		for _, r := range s.files.tree.rows {
			if r.name != "" && s.files.tree.chosen(r.path) {
				got = append(got, relPaths(dir, []string{r.path})[0])
			}
		}
		if !slices.Equal(got, want) {
			t.Helper()
			t.Errorf("chosen %v, want %v", got, want)
		}
	})
}

func TestTreeChoosesSeveral(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"d/x.txt": "", "a.txt": "", "b.txt": "", "c.txt": "", "e.txt": ""})
	clickWith(t, tt, ui.Cmd, "b.txt")
	clickWith(t, tt, ui.Cmd, "e.txt")
	wantChosen(t, s, dir, "b.txt", "e.txt")
	clickWith(t, tt, ui.Cmd, "b.txt")
	wantChosen(t, s, dir, "e.txt")
	clickWith(t, tt, ui.Cmd, "a.txt")
	clickWith(t, tt, ui.Shift, "c.txt")
	wantChosen(t, s, dir, "a.txt", "b.txt", "c.txt")
	// The anchor stays, and ⌘⇧ keeps what was chosen.
	clickWith(t, tt, ui.Shift, "d")
	wantChosen(t, s, dir, "d", "a.txt")
	clickWith(t, tt, ui.Cmd, "c.txt")
	clickWith(t, tt, ui.Cmd|ui.Shift, "e.txt")
	wantChosen(t, s, dir, "d", "a.txt", "c.txt", "e.txt")
	s.locked(func() {
		if s.previewOf(v) != nil || s.panels.open[filepath.Join(dir, "d")] {
			t.Error("choosing opened an item")
		}
	})

	key := func(m ui.Modifiers, k ui.Key) { tt.Key(m, k); tt.Frame(); tt.Frame() }
	key(0, ui.KeyEscape)
	wantChosen(t, s, dir, "e.txt")
	key(ui.Shift, ui.KeyUp)
	key(ui.Shift, ui.KeyUp)
	wantChosen(t, s, dir, "b.txt", "c.txt", "e.txt")
	key(ui.Shift, ui.KeyDown)
	wantChosen(t, s, dir, "c.txt", "e.txt")
	key(ui.Shift, ui.KeyHome)
	wantChosen(t, s, dir, "d", "a.txt", "b.txt", "c.txt", "e.txt")
	key(0, ui.KeyEnd)
	wantChosen(t, s, dir, "e.txt")
	key(ui.Cmd, ui.KeyA)
	wantChosen(t, s, dir, "d", "a.txt", "b.txt", "c.txt", "e.txt")
	// A plain click has only that one again.
	click(t, tt, "d")
	wantChosen(t, s, dir, "d")
}

func TestTreeTrashesSeveral(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"d/x.txt": "x", "a.txt": "a", "b.txt": "b", "keep.txt": "k"})
	click(t, tt, "d")
	see(t, tt, "x.txt")
	clickWith(t, tt, ui.Cmd, "x.txt") // goes with its folder
	clickWith(t, tt, ui.Cmd, "a.txt")
	clickWith(t, tt, ui.Cmd, "b.txt")
	tt.Key(0, ui.KeyDelete)
	see(t, tt, "把 3 项移到"+trashName()+"？")
	see(t, tt, "keep.txt")
	click(t, tt, "移到"+trashName())
	gone := func() bool {
		return !exists(filepath.Join(dir, "d")) && !exists(filepath.Join(dir, "a.txt")) && !exists(filepath.Join(dir, "b.txt"))
	}
	waitFor(t, tt, "deleted items", gone)
	see(t, tt, "已把 3 项移到"+trashName())
	if !exists(filepath.Join(dir, "keep.txt")) {
		t.Fatal("deleted what was not chosen")
	}
	click(t, tt, "撤销")
	waitFor(t, tt, "items put back", func() bool {
		return exists(filepath.Join(dir, "d", "x.txt")) && exists(filepath.Join(dir, "a.txt")) && exists(filepath.Join(dir, "b.txt"))
	})
	until(t, tt, s, func() bool { return !s.files.busy && len(s.files.history) == 0 })
	see(t, tt, "a.txt")
	wantChosen(t, s, dir, "d", "a.txt", "b.txt")
}

// What cannot go stays where it is and is named; the others can be taken back.
func TestTreeMovesSeveral(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c", "to/b.txt": "other"})
	clickWith(t, tt, ui.Cmd, "a.txt")
	clickWith(t, tt, ui.Shift, "c.txt")
	from, _ := tt.Find("b.txt")
	to, _ := tt.Find("to")
	tt.Press(from.X+from.W/2, from.Y+from.H/2)
	for i := range 6 {
		tt.Move(from.X+from.W/2, from.Y+from.H/2+(to.Y-from.Y)*float32(i+1)/6)
		tt.Frame()
	}
	see(t, tt, "共 3 项")
	tt.Release(from.X+from.W/2, to.Y+to.H/2)
	waitFor(t, tt, "dragged files", func() bool {
		return exists(filepath.Join(dir, "to", "a.txt")) && exists(filepath.Join(dir, "to", "c.txt"))
	})
	see(t, tt, "没能移动 1 项：b.txt（这里已经有「b.txt」了）")
	if content(t, filepath.Join(dir, "b.txt")) != "b" || content(t, filepath.Join(dir, "to", "b.txt")) != "other" {
		t.Fatal("a file was replaced")
	}
	see(t, tt, "已移动 2 项")
	wantChosen(t, s, dir, "to/a.txt", "to/c.txt")

	// One that cannot go back is kept to try again.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "撤销")
	waitFor(t, tt, "c.txt back", func() bool { return exists(filepath.Join(dir, "c.txt")) })
	see(t, tt, "没有撤销 1 项：a.txt（这里已经有「a.txt」了）")
	if content(t, filepath.Join(dir, "a.txt")) != "new" {
		t.Fatal("undo replaced a file")
	}
	os.Remove(filepath.Join(dir, "a.txt"))
	s.locked(func() { s.files.tree.focus = true })
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyZ)
	waitFor(t, tt, "a.txt back", func() bool { return exists(filepath.Join(dir, "a.txt")) && !exists(filepath.Join(dir, "to", "a.txt")) })
}

func TestTreeCopiesSeveral(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "b.txt": "b", "to/x.txt": "x"})
	var copied string
	s.locked(func() { s.CopyText = func(text string) { copied = text } })
	clickWith(t, tt, ui.Cmd, "a.txt")
	clickWith(t, tt, ui.Cmd, "b.txt")
	menu(t, tt, "a.txt", "复制相对路径")
	if copied != "a.txt\nb.txt" {
		t.Errorf("copied %q", copied)
	}
	menu(t, tt, "b.txt", "复制 2 项")
	// Right-clicking another item chooses that one alone.
	menu(t, tt, "to", "粘贴")
	waitFor(t, tt, "copies", func() bool {
		return exists(filepath.Join(dir, "to", "a.txt")) && exists(filepath.Join(dir, "to", "b.txt"))
	})
	see(t, tt, "已复制 2 项")
	click(t, tt, "撤销")
	waitFor(t, tt, "copies gone", func() bool {
		return !exists(filepath.Join(dir, "to", "a.txt")) && !exists(filepath.Join(dir, "to", "b.txt"))
	})
	if !exists(filepath.Join(dir, "a.txt")) || !exists(filepath.Join(dir, "to", "x.txt")) {
		t.Error("undo took more than the copies")
	}
}

// One with unsaved edits keeps them all where they are.
func TestTreeSeveralWithUnsaved(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "a", "b.txt": "b"})
	click(t, tt, "b.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	s.locked(func() {
		s.beginEdit(v, nil)
		s.previewOf(v).edit.st.Insert("unsaved")
	})
	clickWith(t, tt, ui.Cmd, "a.txt")
	wantChosen(t, s, dir, "a.txt", "b.txt")
	menu(t, tt, "a.txt", "把 2 项移到"+trashName()+"…")
	see(t, tt, "「b.txt」有没保存的修改，先保存或放弃再删除")
	s.locked(func() {
		if s.files.confirm != nil {
			t.Error("asks to delete unsaved edits")
		}
	})
}

// A trash that fails for one of them leaves that one, and says so.
func TestTreeTrashFailsForOne(t *testing.T) {
	s, tt, _, dir := treeWS(t, map[string]string{"a.txt": "a", "b.txt": "b"})
	s.locked(func() {
		trash := s.Trash
		s.Trash = func(p string) error {
			if strings.HasSuffix(p, "a.txt") {
				return errors.New("磁盘忙")
			}
			return trash(p)
		}
	})
	clickWith(t, tt, ui.Cmd, "a.txt")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Frame()
	tt.Frame()
	menu(t, tt, "a.txt", "把 2 项移到"+trashName()+"…")
	click(t, tt, "移到"+trashName())
	see(t, tt, "没能删除 1 项：a.txt（磁盘忙）")
	if !exists(filepath.Join(dir, "a.txt")) || exists(filepath.Join(dir, "b.txt")) {
		t.Error("the wrong one went")
	}
}

func TestReplaceTakenBack(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "old a\n", "b.txt": "old b\n", "c.txt": "old c\n"})
	a, b, c := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt"), filepath.Join(dir, "c.txt")
	click(t, tt, "a.txt")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	s.locked(func() { s.beginEdit(v, nil) })
	click(t, tt, "搜索内容")
	tt.Type("old")
	see(t, tt, "3 个文件里有 3 处")
	click(t, tt, "替换")
	if tt.HasText("撤销上次替换") {
		t.Error("offers to take back nothing")
	}
	click(t, tt, "替换为")
	tt.Type("new")
	click(t, tt, "全部替换…")
	see(t, tt, "替换 3 个文件里的 3 处？")
	s.locked(func() { s.files.confirm.run(); s.files.confirm = nil })
	waitFor(t, tt, "replaced text", func() bool { return content(t, c) == "new c\n" })
	see(t, tt, "撤销上次替换")
	if err := os.WriteFile(b, []byte("new b, and more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "撤销上次替换")
	until(t, tt, s, func() bool {
		return strings.HasPrefix(s.files.search.note, "已撤销替换，恢复了 2 个文件。")
	})
	s.locked(func() {
		if n := s.files.search.note; !strings.Contains(n, "b.txt（替换之后文件又改过）") {
			t.Error(n)
		}
		if e := s.sideOf(v).previewByPath(a).edit; e.buf.String() != "old a\n" || e.buf.Modified() {
			t.Errorf("the open editor has %q", e.buf.String())
		}
		if s.lastReplace(dir) != nil {
			t.Error("can be taken back again")
		}
	})
	if content(t, a) != "old a\n" || content(t, b) != "new b, and more\n" || content(t, c) != "old c\n" {
		t.Error(content(t, a), content(t, b), content(t, c))
	}
}
