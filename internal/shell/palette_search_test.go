package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestPaletteDestinations(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "first", "second")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots.contacts = []app.Contact{{ID: "helper", Name: "助手", Home: "local", Signature: "整理资料"}}
	s.bots.board = []app.BoardItem{{Card: board.Card{ID: "ticket", Title: "修复渲染", Project: &board.Project{IssueID: "417", Repo: "org/repo"}}}}
	v.tasks["first"].side.open(sideTab{kind: tabBrowser, id: "web", url: "http://localhost:7345/path?token=not-indexed"})
	all := s.commands()
	for query, want := range map[string]string{"@": "bot", "@资料": "bot", ">设置": "", "标签页": "tab", "7345": "port", "#417": "issue", "压缩时机": "setting", "＠资料": "bot", "》设置": "", "permision": "setting"} {
		list := matchCommands(all, query)
		if len(list) == 0 || list[0].source != want {
			t.Errorf("%s: got %v", query, list)
		}
	}
	for _, item := range matchCommands(all, ">") {
		if item.source != "" {
			t.Errorf("noncommand: %s", item.key)
		}
	}
	if len(matchCommands(all, "not-indexed")) != 0 {
		t.Fatal("leaked URL query")
	}
	matchCommands(all, "7345")[0].run()
	if v.current != "first" || v.tasks["first"].side.cur != "web" {
		t.Fatal("tab did not open on owning task")
	}
	matchCommands(all, "#417")[0].run()
	if s.page != PageTasks || s.taskSel != "b:ticket" {
		t.Fatal("wrong issue")
	}
	matchCommands(all, "压缩时机")[0].run()
	if s.page != PageSettings || !s.isSectionOpen("model:advanced", false) {
		t.Fatal("wrong setting")
	}
}

func TestPaletteLocalSearch(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	openPage(s, v, "one", "two")
	for _, sub := range []string{"src", ".git", "node_modules"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "Palette.go"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(dir, "src", "Palette.go")
	v.tasks["two"].side.open(sideTab{id: fileTabID(path), kind: tabFile, path: path})
	files, err := s.fileSource(dir)(t.Context(), v.ws.ID, "palette.go")
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v: %v", files, err)
	}
	files[0].Open()
	if v.tasks["two"].side.cur != fileTabID(path) {
		t.Fatal("did not reuse open file")
	}
	v.tasks["one"].session.Entries = []*events.Entry{{Kind: events.User, Text: "绘制星图"}, {Kind: events.Assistant, Text: "已经得到 7 颗星星"}, {Text: "privateToolText"}}
	source := s.chatSource()
	hits, err := source(t.Context(), "", "星星 7")
	if err != nil || len(hits) != 1 {
		t.Fatalf("chats %v: %v", hits, err)
	}
	hits[0].Open()
	if v.current != "one" {
		t.Fatal("wrong chat")
	}
	if hits, _ := source(t.Context(), "", "privateToolText"); len(hits) != 0 {
		t.Fatal("indexed non-message")
	}
}

func TestPaletteSearchCancellation(t *testing.T) {
	s, tt := newShell(t)
	started := make(chan struct{})
	canceled := make(chan struct{})
	opened := ""
	s.PaletteSources.Issues = func(ctx context.Context, ws, q string) ([]PaletteHit, error) {
		if q == "old" {
			close(started)
			<-ctx.Done()
			close(canceled)
		}
		return []PaletteHit{{ID: "row", Title: "工单" + q, Open: func() { opened = q }}}, nil
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Type("old")
	tt.Frame()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("search did not start: %v", tt.Texts())
	}
	tt.Type("2")
	tt.Frame()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("superseded search not canceled")
	}
	until(t, tt, s, func() bool { return s.palette.lookup != nil && s.palette.lookup.pending == 0 })
	if !tt.HasText("工单old2") {
		t.Fatalf("missing results: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if opened != "old2" || s.palette.open {
		t.Fatalf("selection: %q", opened)
	}
}

func TestPaletteFilesFollowGit(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"cmd/main.go", "main/notes.txt", "dist/main.js", "gone/main.c", ".gitignore"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("dist/\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "gone"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if err := os.Remove(filepath.Join(dir, "gone", "main.c")); err != nil {
		t.Fatal(err)
	}
	s, _ := newShell(t)
	s.openPalette()
	source := s.fileSource(dir)
	names := func(q string) (out []string) {
		hits, err := source(t.Context(), "", q)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hits {
			out = append(out, h.ID)
		}
		return out
	}
	// The name first, then the folder; ignored and removed files are out.
	if got := names("main"); !slices.Equal(got, []string{"cmd/main.go", "main/notes.txt"}) {
		t.Fatalf("got %v", got)
	}
	if got := names("main notes"); !slices.Equal(got, []string{"main/notes.txt"}) {
		t.Fatalf("got %v", got)
	}
	if len(s.palette.cache.files[dir]) == 0 {
		t.Fatal("listing not kept for the next letter")
	}
}

func TestOneSlip(t *testing.T) {
	for _, w := range []string{"theme", "thme", "themme", "thmee", "thexe"} {
		if !oneSlip(w, "theme") || !oneSlip("theme", w) {
			t.Errorf("%s refused", w)
		}
	}
	for _, w := range []string{"tmeeh", "th", "token", "主题色们"} {
		if oneSlip(w, "theme") {
			t.Errorf("%s taken", w)
		}
	}
}

// A tracked repository larger than the non-git walk cap must still be searched
// as a whole: the cap only bounds a folder walked on disk.
func TestPaletteFilesKeepLargeGitRepository(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src", "renderer")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range maxListFiles + 5 {
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%05d.go", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "zz"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "zz", "needle.go"), []byte("package zz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	files, truncated, err := listFiles(t.Context(), dir)
	if err != nil || truncated || len(files) != maxListFiles+6 {
		t.Fatalf("git listing: %d truncated=%v %v", len(files), truncated, err)
	}
	s, _ := newShell(t)
	s.openPalette()
	hits, err := s.fileSource(dir)(t.Context(), "", "needle.go")
	if err != nil || len(hits) != 1 || hits[0].ID != "zz/needle.go" {
		t.Fatalf("large repo search: %v %v", hits, err)
	}
}

// A non-git folder cut off by the walk caps still returns what it read and
// tells the palette its listing is incomplete.
func TestPaletteNonGitListingReportsTruncation(t *testing.T) {
	dir := t.TempDir()
	for i := range maxListFiles + 5 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.go", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "zz-needle.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	files, truncated, err := listFiles(t.Context(), dir)
	if err != nil || !truncated || len(files) != maxListFiles {
		t.Fatalf("non-git listing: %d truncated=%v %v", len(files), truncated, err)
	}
	s, tt := newShell(t)
	taskPage(t, s, dir)
	tt.Frame()
	s.mu.Lock()
	s.openPalette()
	s.palette.query = "zz-needle"
	s.mu.Unlock()
	tt.Frame()
	until(t, tt, s, func() bool { return s.palette.lookup != nil && s.palette.lookup.pending == 0 })
	tt.Frame()
	if !tt.HasText("文件列表已截断") {
		t.Fatalf("truncation hint missing: %v", tt.Texts())
	}
	// A query matching kept files still shows the hint beside them.
	s.mu.Lock()
	s.palette.query = "f00001"
	s.mu.Unlock()
	tt.Frame()
	until(t, tt, s, func() bool { return s.palette.lookup != nil && s.palette.lookup.pending == 0 })
	tt.Frame()
	if !tt.HasText("f00001.go") || !tt.HasText("文件列表已截断") {
		t.Fatalf("partial search hint with results missing: %v", tt.Texts())
	}
}

func TestPaletteOpensPortsPanel(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	for _, cmd := range matchCommands(s.commands(), "端口") {
		if cmd.key == "ports" {
			s.mu.Unlock()
			t.Fatal("ports command without a workspace")
		}
	}
	s.mu.Unlock()
	v := taskPage(t, s, t.TempDir())
	openPage(s, v, "chat-ports")
	s.mu.Lock()
	for _, q := range []string{"端口", "port"} {
		list := matchCommands(s.commands(), q)
		if len(list) == 0 || list[0].key != "ports" {
			s.mu.Unlock()
			t.Fatalf("%s: got %v", q, list)
		}
	}
	matchCommands(s.commands(), "端口")[0].run()
	st := s.sideOf(v)
	title := ""
	if front := st.front(); front != nil {
		title = s.tabTitle(*front, v)
	}
	s.mu.Unlock()
	if title != "端口" {
		t.Fatalf("ports panel did not open: front = %q", title)
	}
}
