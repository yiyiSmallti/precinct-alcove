package shell

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func viewerFixture(t *testing.T, old, cur string) (*Shell, *ui.Tester, *diffState) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	s, tt := newShell(t)
	tt.SetSize(1300, 850)
	a, b := t.TempDir(), t.TempDir()
	for root, text := range map[string]string{a: old, b: cur} {
		if err := os.WriteFile(filepath.Join(root, "foo.go"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	index, err := worktree.LayerViewer(a, b, []string{"foo.go"})
	if err != nil {
		t.Fatal(err)
	}
	d := &diffState{title: "测试", layerWS: "ws", layerSession: "task", browser: s.newDiffBrowser(index, ""), res: &index.Diff}
	s.mu.Lock()
	s.diff = d
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	return s, tt, d
}

func TestDiffBrowserControlsAndComment(t *testing.T) {
	mid := strings.Repeat("same\n", 12)
	s, tt, d := viewerFixture(t, "first\nOLD\n"+mid+"last\n", "first\nNEW\n"+mid+"end\n")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v, %v", err, tt.Texts())
		}
		tt.Frame()
	}
	v := d.browser
	click("单列")
	click("自动换行")
	click("折叠未改动")
	click("文件树（1）")
	if !v.prefs.Split || !v.prefs.Wrap || !v.prefs.Fold || !v.prefs.Tree {
		t.Fatal(v.prefs)
	}
	if next := s.newDiffBrowser(v.index, ""); next.prefs != v.prefs {
		t.Fatalf("prefs %+v", next.prefs)
	}
	click("展开 6 行未改动内容")
	if len(v.rows) != 16 {
		t.Fatalf("expanded: %v", v.rows)
	}
	click("下一处")
	if v.current.b != 2 {
		t.Fatal(v.current)
	}
	tt.Key(0, ui.KeyF7)
	tt.Frame()
	if v.current.b != 15 {
		t.Fatal(v.current)
	}
	click("上一处")
	if v.current.b != 2 {
		t.Fatal(v.current)
	}
	a, ok := tt.Find("OLD")
	b, ok2 := tt.Find("NEW")
	if !ok || !ok2 || a.X >= b.X || a.Y != b.Y {
		t.Fatalf("split %v %v %v", a, b, tt.Texts())
	}
	tt.Press(b.X+2, b.Y+4)
	tt.Move(b.X+2, b.Y+b.H*2+4)
	tt.Release(b.X+2, b.Y+b.H*2+4)
	tt.Frame()
	if d.selFrom != 2 || d.selTo != 4 || d.selOld {
		t.Fatalf("picked %s:%d-%d old=%v %v", d.selFile, d.selFrom, d.selTo, d.selOld, tt.Texts())
	}
	click("评论内容")
	tt.Type("请修改")
	click("添加评论")
	if len(d.comments) != 1 || !slices.Equal(d.comments[0].Lines, []string{"+NEW", "+same", "+same"}) {
		t.Fatal(d.comments)
	}
	if !tt.HasText("发给 agent（1）") {
		t.Fatalf("no review %v", tt.Texts())
	}
	until(t, tt, s, func() bool { saved, _ := s.reviews().List(reviewKey(d)); return len(saved) == 1 })
}

func TestDiffBrowserLargeOnDemand(t *testing.T) {
	s, tt, d := viewerFixture(t, "", strings.Repeat("line\n", 12000)+"bottom\n")
	v := d.browser
	if v.parts[0].data != nil || v.parts[0].viewed {
		t.Fatal("eager")
	}
	if err := tt.Click("加载大文件（12001 行改动）"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return v.parts[0].data != nil })
	tt.Frame()
	if len(v.rows) != 12002 || !v.parts[0].viewed || len(tt.Texts()) > 1000 {
		t.Fatalf("%d rows, %v, %d texts", len(v.rows), v.parts[0].viewed, len(tt.Texts()))
	}
	v.list.ScrollToEnd()
	tt.Frame()
	if !tt.HasText("bottom") {
		t.Fatal("last row missing")
	}
}

func TestDiffBrowserWhitespaceAndSyntax(t *testing.T) {
	_, tt, d := viewerFixture(t, "   var x = 1\nvar y = 2\n", "var x = 1 \nvar y = 3\n")
	v := d.browser
	if len(v.jumps) != 1 || v.rows[v.jumps[0]].a != 2 {
		t.Fatal(v.rows)
	}
	if err := tt.Click("忽略空白"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v.rows[v.jumps[0]].a != 1 {
		t.Fatal(v.rows)
	}
	l := lookFor(app.Appearance{}, false)
	src := v.parts[0].data.cur
	spans := diffSyntax(&src, 1, nil, l.theme.Text, l.theme.Accent, "mono", editor.DefaultTheme(l.theme))
	if len(spans) < 2 || spans[0].Color == l.theme.Text {
		t.Fatal(spans)
	}
	cs := []review.Comment{{File: "foo.go", From: 1, To: 1, Lines: []string{"-   var x = 1"}, SentAt: time.Now()}}
	v.markReviews(cs)
	if cs[0].Resolved {
		t.Fatal("unchanged quote")
	}
}

func TestDiffBrowserImageAndTree(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for root, w := range map[string]int{a: 3, b: 7} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, 4))); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "demo.png"), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	index, err := worktree.LayerViewer(a, b, []string{"demo.png"})
	if err != nil {
		t.Fatal(err)
	}
	p := readDiffContent(index, 0)
	if !p.picture || p.pictures[0] == nil || p.pictures[1] == nil {
		t.Fatal(p.err)
	}
	x, _ := p.pictures[0].Size()
	y, _ := p.pictures[1].Size()
	if x != 3 || y != 7 {
		t.Fatal(x, y)
	}
	index.Files = append(index.Files, worktree.FileDiff{Path: "src/app.go", OldPath: "旧名", Status: "renamed"})
	v := diffBrowser{index: index, parts: []diffPart{{viewed: true}, {}}, unseen: true, query: "旧名"}
	rows := v.treeRows()
	if len(rows) != 2 || rows[0].name != "src" || rows[1].file != 1 {
		t.Fatal(rows)
	}
	v.excluded = map[string]bool{".go": true}
	if len(v.treeRows()) != 0 {
		t.Fatal("extension filter")
	}
}

func TestDiffBrowserWrapAndHorizontal(t *testing.T) {
	long := strings.Repeat("alpha beta ", 40)
	_, tt, d := viewerFixture(t, "base\n", "start\n"+long+"\nfinish\n")
	before, _ := tt.Find("finish")
	first, _ := tt.Find("start")
	tt.Scroll(first.X+30, first.Y+3, 140, 0)
	tt.Frame()
	if d.browser.scroll.X <= 0 {
		t.Fatal("unwrapped line doesn't scroll")
	}
	if err := tt.Click("自动换行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	after, ok := tt.Find("finish")
	if !ok || after.Y <= before.Y+diffRowH || d.browser.scroll.MaxX > 0 {
		t.Fatalf("wrap %v -> %v max %.1f", before, after, d.browser.scroll.MaxX)
	}
}

func TestDiffBrowserPrefsBackup(t *testing.T) {
	name := filepath.Join(t.TempDir(), "diff-view.json")
	original := []byte(`{"Future":{"keep":true},"Tree":false}`)
	if err := os.WriteFile(name, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeDiffPrefs(name, diffPrefs{Tree: true}); err != nil {
		t.Fatal(err)
	}
	backup, _ := os.ReadFile(name + ".bak")
	saved, _ := os.ReadFile(name)
	if !bytes.Equal(original, backup) || !bytes.Contains(saved, []byte(`"keep": true`)) || !bytes.Contains(saved, []byte(`"Tree": true`)) {
		t.Fatal(string(saved), string(backup))
	}
}

func TestDiffBrowserOldSideAndClickRange(t *testing.T) {
	_, tt, d := viewerFixture(t, "one\ntwo\nthree\n", "ONE\nTWO\nTHREE\n")
	if err := tt.Click("单列"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, text := range []string{"one", "three"} {
		if err := tt.Click(text); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !d.selOld || !slices.Equal(d.browser.quote(d), []string{"-one", "-two", "-three"}) {
		t.Fatalf("%v %d-%d %v", d.selOld, d.selFrom, d.selTo, d.browser.quote(d))
	}
}
