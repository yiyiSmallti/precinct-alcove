package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func diffClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v: %v", err, tt.Texts())
	}
	tt.Frame()
}

func TestDiffBrowserSideSwitch(t *testing.T) {
	_, tt, d := viewerFixture(t, "before\n", "after\n")
	diffClick(t, tt, "单列")
	for _, item := range []struct{ text, quote string }{{"before", "-before"}, {"after", "+after"}, {"before", "-before"}} {
		diffClick(t, tt, item.text)
		if got := d.browser.quote(d); !slices.Equal(got, []string{item.quote}) {
			t.Fatalf("%s: %q", item.text, got)
		}
	}
	diffClick(t, tt, "before")
	if d.selFile != "" {
		t.Fatal("same side should deselect")
	}
}

func TestDiffBrowserFoldedReview(t *testing.T) {
	mid := "a\nb\nc\nprivate-setting\nd\ne\nf\n"
	s, tt, d := viewerFixture(t, "oldStart\n"+mid+"oldEnd\n", "newStart\n"+mid+"newEnd\n")
	diffClick(t, tt, "单列")
	diffClick(t, tt, "折叠未改动")
	first, ok := tt.Find("newStart")
	last, ok2 := tt.Find("newEnd")
	if !ok || !ok2 || tt.HasText("private-setting") {
		t.Fatal(tt.Texts())
	}
	tt.Press(first.X+1, first.Y+4)
	tt.Move(last.X+1, last.Y+4)
	tt.Release(last.X+1, last.Y+4)
	tt.Frame()
	if d.selFrom != 1 || d.selTo != 9 || d.selOld {
		t.Fatalf("bad drag: %d-%d old %v", d.selFrom, d.selTo, d.selOld)
	}
	diffClick(t, tt, "评论内容")
	tt.Type("检查改动")
	diffClick(t, tt, "添加评论")
	saved, err := s.reviews().List(reviewKey(d))
	if err != nil || len(saved) != 0 || len(d.comments) != 0 || review.Message(d.comments) != "" || d.browser.selectionErr == "" || d.draft == "" {
		t.Fatalf("unsafe comment: %+v, %v", d.comments, err)
	}
	diffClick(t, tt, "展开 1 行未改动内容")
	if !tt.HasText("private-setting") || len(d.browser.quote(d)) != 9 {
		t.Fatal(tt.Texts())
	}
	diffClick(t, tt, "添加评论")
	until(t, tt, s, func() bool { cs, _ := s.reviews().List(reviewKey(d)); return len(cs) == 1 })
	if !strings.Contains(review.Message(d.comments), "+private-setting") {
		t.Fatal(d.comments)
	}
}

func TestDiffBrowserReloadDraftAndRestoredDeletion(t *testing.T) {
	s, tt, d := viewerFixture(t, "deleted\nkeep\nbase\n", "keep\nchanged\n")
	root := d.browser.index.Root()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	run("init", "-q")
	write := func(data string) {
		if err := os.WriteFile(filepath.Join(root, "foo.go"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("deleted\nkeep\nbase\n")
	run("add", "foo.go")
	run("commit", "-qm", "base")
	write("keep\nchanged\n")
	s.mu.Lock()
	// The workspace's own folder against HEAD, read in place.
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "reload", Name: "reload", Dir: root})
	d.ws, d.layerSession, d.taskID = "reload", "", "task"
	d.info = worktree.Info{Path: root, Base: "HEAD"}
	d.comments = []review.Comment{{ID: "cm", File: "foo.go", From: 1, To: 1, Lines: []string{"-deleted"}, SentAt: time.Now()}}
	d.reviewLoaded = true
	d.browser.markReviews(d.comments)
	s.mu.Unlock()
	tt.Frame()
	if d.comments[0].Resolved {
		t.Fatal("deletion is still present")
	}
	diffClick(t, tt, "changed")
	diffClick(t, tt, "评论内容")
	tt.Type("草稿")
	write("added\ndeleted\nkeep\nchanged\n")
	before := d.browser
	diffClick(t, tt, "刷新")
	until(t, tt, s, func() bool { return !d.loading })
	if d.err != "" || d.browser == before || d.selFile != "" || d.selFrom != 0 || d.selTo != 0 || d.draft != "草稿" || tt.HasText("添加评论") || !d.comments[0].Resolved {
		t.Fatalf("reload %v %q %q %+v", d.err, d.selFile, d.draft, d.comments)
	}
	diffClick(t, tt, "changed")
	if d.selFrom != 4 || d.draft != "草稿" || !slices.Equal(d.browser.quote(d), []string{"+changed"}) {
		t.Fatalf("new selection: %d, %q", d.selFrom, d.draft)
	}
}

func TestDiffBrowserMinified(t *testing.T) {
	s, tt, d := viewerFixture(t, "", strings.Repeat("x", 20<<20))
	v := d.browser
	if v.parts[0].data != nil || !v.deferred(0) {
		t.Fatal("eager single-line file")
	}
	diffClick(t, tt, "加载大文件（1 行改动）")
	until(t, tt, s, func() bool { return v.parts[0].data != nil })
	p := v.parts[0].data
	if !p.limited || len(p.cur.lines) != 0 || !tt.HasText(p.err) {
		t.Fatalf("unbounded render: %s", p.err)
	}
	// A single row below the file limit still needs a layout bound. The
	// cut falls in the middle of a UTF-8 character.
	line := strings.Repeat("中", 20000) + "hidden-tail"
	src := sourceLines("foo.go", []byte(line))
	spans := diffSyntax(&src, 1, nil, ui.Transparent, ui.Transparent, "", nil)
	if len(spans) != 1 || !utf8.ValidString(spans[0].Text) || len(spans[0].Text) > diffLineBytes+100 || strings.Contains(spans[0].Text, "hidden-tail") || src.width > diffLineBytes {
		t.Fatal("unbounded or broken preview")
	}
	_, _, short := viewerFixture(t, "", line)
	pickLine(short, "foo.go", 1)
	if short.browser.quote(short) != nil {
		t.Fatal("quoted undisplayed tail")
	}
}

func TestDiffBrowserSaveSequence(t *testing.T) {
	s, tt, d := viewerFixture(t, "old\n", "new\n")
	for _, label := range []string{"单列", "折叠未改动", "自动换行", "并排", "自动换行", "文件树（1）"} {
		diffClick(t, tt, label)
	}
	want := d.browser.prefs
	if got := s.newDiffBrowser(d.browser.index, "").prefs; got != want {
		t.Fatalf("immediate reopen: %+v want %+v", got, want)
	}
	s.saves.pending.Wait()
	var saved diffPrefs
	if err := fsutil.ReadJSON(s.diffPrefsPath(), &saved); err != nil || saved != want {
		t.Fatalf("saved %+v want %+v: %v", saved, want, err)
	}
}

func TestDiffBrowserOpenLiteralBinary(t *testing.T) {
	s, tt, d := viewerFixture(t, "", "x\x00y")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := d.browser.index.Root()
	name := "~/Documents/private.txt"
	want := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(want), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "foo.go"), want); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	s.mu.Lock()
	d.browser.index.Files[0].Path = name
	d.ws = "test-diff"
	s.OpenPath = func(path string) error { t.Errorf("unexpected default open %s", path); return nil }
	s.Previews = func(ws, path string) bool { opened <- path; return true }
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("二进制文件") {
		t.Fatal(tt.Texts())
	}
	diffClick(t, tt, "打开")
	select {
	case got := <-opened:
		if got != want {
			t.Fatalf("opened %q want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no preview request")
	}
}

func TestDiffBrowserPrefsWhileWriting(t *testing.T) {
	s, tt, d := viewerFixture(t, "old\n", "new\n")
	q := &s.diffSave
	// Hold the first write while the user interacts and immediately reopens.
	q.pending = &diffPrefs{}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan []diffPrefs, 1)
	go func() {
		var writes []diffPrefs
		q.flush(s.diffPrefsPath(), func(_ string, p diffPrefs) error {
			if len(writes) == 0 {
				close(started)
				<-release
			}
			writes = append(writes, p)
			return nil
		})
		done <- writes
	}()
	<-started
	defer close(release)
	diffClick(t, tt, "单列")
	diffClick(t, tt, "自动换行")
	want := diffPrefs{Split: true, Wrap: true}
	if got := s.newDiffBrowser(d.browser.index, "").prefs; got != want {
		t.Fatalf("queued %+v", got)
	}
	release <- struct{}{}
	if writes := <-done; !slices.Equal(writes, []diffPrefs{{}, want}) {
		t.Fatalf("writes %+v", writes)
	}
}
