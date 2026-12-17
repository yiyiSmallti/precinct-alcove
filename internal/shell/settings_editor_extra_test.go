package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tabs "github.com/yiyiSmallti/precinct-alcove/internal/core/tablayout"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/textenc"
)

// 设置 > 通用 > 文件显示与打开 reaches an open editor and is still there after a restart.
func TestSettingsEditorExtraApplies(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"main.go": "package main\n"})
	fp := editFile(t, s, tt, v, dir, "main.go")
	s.locked(func() {
		if st := fp.edit.st; st.LineHeight != 0 || st.Font.Weight != 0 || st.Font.Features != "" {
			t.Errorf("defaults: %v %+v", st.LineHeight, st.Font)
		}
		s.page, s.prefs.tab = PageSettings, tabOther
		s.setSectionOpen(editorExtraFold, true)
	})
	tt.SetSize(1280, 6000)
	see(t, tt, "很宽松")
	click(t, tt, "很宽松")
	click(t, tt, "粗")
	tt.Frame()
	s.locked(func() {
		if st := fp.edit.st; st.LineHeight != 2 || st.Font.Weight != 700 {
			t.Errorf("not applied: %v %+v", st.LineHeight, st.Font)
		}
		s.settings.Diff.NoLigatures = true
		s.applyEditorSettingsToOpen()
		if !strings.Contains(fp.edit.st.Font.Features, "liga=0") {
			t.Errorf("ligatures: %+v", fp.edit.st.Font)
		}
	})
	s.saves.pending.Wait()
	if st, err := s.App.Settings(); err != nil || st.Diff.LineHeight != 200 || st.Diff.FontWeight != 700 {
		t.Fatalf("saved %+v, %v", st.Diff, err)
	}
}

func TestSettingsFilesOpenAsChosen(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"main.go": "package main\n", "a.md": "# A\n"})
	s.locked(func() { s.settings.Diff.InlineBlame, s.settings.Diff.MarkdownSource = true, true })
	open := func(name string) *filePreviewState {
		click(t, tt, name)
		until(t, tt, s, func() bool { return s.selectedFile(v.ws.ID) == filepath.Join(dir, name) })
		return s.previewOf(v)
	}
	if fp := open("main.go"); !fp.blame || !strings.Contains(fp.url, "blame=1") {
		t.Errorf("no authors: %+v", fp.url)
	}
	if fp := open("a.md"); fp.blame || !strings.Contains(fp.url, "view=source") {
		t.Errorf("not the source: %+v", fp.url)
	}
}

func TestSettingsPreviewTab(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n", "d.txt": "d\n"})
	s.locked(func() { s.settings.Diff.PreviewTabs = true })
	open := func(name string) {
		t.Helper()
		s.locked(func() { s.pickRow(v, treeRow{path: filepath.Join(dir, name), name: name}) })
		until(t, tt, s, func() bool { return s.selectedFile(v.ws.ID) == filepath.Join(dir, name) })
	}
	want := func(names ...string) {
		t.Helper()
		var got []string
		s.locked(func() {
			for _, x := range s.sideOf(v).tabs {
				got = append(got, filepath.Base(x.path))
			}
		})
		if strings.Join(got, " ") != strings.Join(names, " ") {
			t.Fatalf("tabs %v, want %v", got, names)
		}
	}
	open("a.txt")
	open("b.txt")
	want("b.txt")
	s.locked(func() { s.keepGlance(v, filepath.Join(dir, "b.txt")) }) // a double click
	open("c.txt")
	want("b.txt", "c.txt")
	open("b.txt")
	open("d.txt")
	want("b.txt", "d.txt")
	click(t, tt, "编辑")
	until(t, tt, s, func() bool { return s.previewOf(v).edit != nil })
	open("a.txt")
	want("b.txt", "d.txt", "a.txt")
	s.locked(func() { s.settings.Diff.PreviewTabs = false })
	open("c.txt")
	want("b.txt", "d.txt", "a.txt", "c.txt")
}

func TestSettingsPreviewTabInASplit(t *testing.T) {
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"})
	s.locked(func() {
		s.settings.Diff.PreviewTabs = true
		s.sideOf(v).hide()
		s.deskStart(v, tabs.Right)
		l := v.desk.layout
		l.Open(l.Group(l.Focus), tabs.Tab{Kind: tabs.Tree})
		v.desk.dirty = true
	})
	see(t, tt, "新建文件夹")
	page := func(name string) bool {
		g, _ := v.desk.layout.Find(tabs.Tab{Kind: tabs.File, Resource: name}.Key())
		return g != nil
	}
	open := func(name string) {
		at := s.files.desk
		s.openGlance(v, filepath.Join(dir, name))
		if at == nil {
			t.Error("the tree is in no split")
		}
	}
	s.locked(func() { open("a.txt") })
	until(t, tt, s, func() bool { return page("a.txt") })
	s.locked(func() { open("b.txt") })
	until(t, tt, s, func() bool { return page("b.txt") && !page("a.txt") })
	s.locked(func() { s.keepGlance(v, filepath.Join(dir, "b.txt")); open("c.txt") })
	until(t, tt, s, func() bool { return page("b.txt") && page("c.txt") })
}

func TestSettingsTreeLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege")
	}
	s, tt, v, dir := treeWS(t, map[string]string{"a.txt": "a\n"})
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "inside.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	s.locked(func() {
		s.OpenPath = func(p string) error { opened <- p; return nil }
		s.staleFiles(dir)
	})
	see(t, tt, "linked")
	click(t, tt, "linked")
	see(t, tt, "inside.txt")
	s.locked(func() { s.settings.Files.NoFollowLinks = true })
	tt.Frame()
	if tt.HasText("inside.txt") {
		t.Fatal("the linked folder is still open")
	}
	click(t, tt, "linked")
	if got := <-opened; got != filepath.Join(dir, "linked") || len(s.sideOf(v).tabs) != 0 {
		t.Fatalf("opened %q, tabs %v", got, s.sideOf(v).tabs)
	}
}

// The settings page and the viewer's buttons change the same options.
func TestSettingsDiffBothWays(t *testing.T) {
	gbk := func(s string) string {
		return strings.NewReplacer("中文", "\xd6\xd0\xce\xc4", "改动", "\xb8\xc4\xb6\xaf").Replace(s)
	}
	s, tt, d := viewerFixture(t, gbk("// 中文\n"), gbk("// 中文改动\n"))
	if !tt.HasText("二进制文件") {
		t.Fatal("the default reads UTF-8 only", tt.Texts())
	}
	diffClick(t, tt, "单列")
	s.locked(func() {
		p := s.diffPrefsShown()
		if !p.Split {
			t.Error("the settings page missed the viewer's button")
		}
		p.Wrap, p.Encoding = true, textenc.Auto
		s.setDiffPrefs(p)
	})
	until(t, tt, s, func() bool { p := d.browser.parts[0].data; return p != nil && !p.binary })
	if got := d.browser.parts[0].data.cur.lines[0]; got != "// 中文改动" || !d.browser.prefs.Wrap {
		t.Fatalf("read %q, %+v", got, d.browser.prefs)
	}
	s.saves.pending.Wait()
	s.locked(func() { s.diffSave.shown = nil }) // another start
	if p := s.diffPrefsShown(); !p.Split || !p.Wrap || p.Encoding != textenc.Auto {
		t.Fatalf("reopened: %+v", p)
	}
	s.locked(func() {
		s.diff = nil
		s.page, s.prefs.tab = PageSettings, tabOther
		s.setSectionOpen(diffSettingsFold, true)
	})
	tt.SetSize(1280, 6000)
	see(t, tt, "对比方式")
	click(t, tt, "单列")
	if s.newDiffBrowser(d.browser.index, "").prefs.Split {
		t.Fatal("the next diff is still side by side")
	}
}
