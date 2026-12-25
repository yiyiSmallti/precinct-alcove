package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func writeCardResultFile(t *testing.T, dir, rel string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func cardResultPNG(t *testing.T, r, g, b byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// holdContacts keeps the contacts from being read for the rest of the test:
// a read replaces the board a test set with the app's empty one. It waits
// for one still under way first.
func holdContacts(t *testing.T, s *Shell) {
	t.Helper()
	if _, held := heldContacts.LoadOrStore(s, true); held {
		return
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		if !s.bots.loading {
			s.bots.loading = true
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the contacts are still being read")
		}
	}
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.bots.loading = false
		heldContacts.Delete(s)
	})
}

var heldContacts sync.Map // *Shell

func setCardResultsPage(t *testing.T, s *Shell, card board.Card, contacts []app.Contact) {
	t.Helper()
	holdContacts(t, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots.contacts = contacts
	s.bots.board = []app.BoardItem{{Card: card, AssigneeName: "小助手"}}
	s.page, s.taskSel = PageTasks, "b:"+card.ID
}

// waitCardResults draws until the card's files are listed as the card now
// stands, as the listing is worked out off the UI thread: a frame is drawn
// first, so a card changed since asks to be listed anew before we look.
func waitCardResults(t *testing.T, tt *ui.Tester, s *Shell, id string) []cardResultFile {
	t.Helper()
	tt.Frame()
	var files []cardResultFile
	until(t, tt, s, func() bool { // under s.mu
		e := s.cardResults.cache[id]
		if e == nil || e.loading {
			return false
		}
		for _, it := range s.bots.board {
			if it.ID == id {
				if q, ok := s.cardResultQuery(&it); ok && e.sig != cardResultSignature(q, s.cardResults.focusGen) {
					return false
				}
			}
		}
		files = e.files
		return true
	})
	tt.Frame()
	return files
}

func noticeOf(s *Shell) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notice
}

func TestCardResultFilesKindsAndSecurity(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	for _, d := range []string{dir, filepath.Join(root, "outside")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "pic.png", chatTestPNG(t))
	writeCardResultFile(t, dir, "page.html", []byte("<h1>hi</h1>"))
	writeCardResultFile(t, dir, "notes.md", []byte("# notes"))
	writeCardResultFile(t, dir, "readme.txt", []byte("plain text"))
	writeCardResultFile(t, dir, "doc.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	writeCardResultFile(t, dir, "data.zip", []byte("PK\x03\x04"))
	outside := writeCardResultFile(t, root, "outside/secret.txt", []byte("secret"))
	linkOK := true
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		linkOK = false
	}
	if err := os.Symlink(filepath.Join(root, "outside"), filepath.Join(dir, "escape")); err != nil {
		linkOK = false
	}
	if !linkOK {
		t.Log("symlinks unavailable; link escape cases skipped")
	}
	card := board.Card{ID: "card-types", Title: "成果类型", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{
			"pic.png", "page.html", "notes.md", "readme.txt", "doc.pdf", "data.zip",
			"missing.txt", "../outside/secret.txt", outside, "link.txt", "escape/secret.txt",
			"sub/../pic.png",
		}}}
	setCardResultsPage(t, s, card, nil)
	files := waitCardResults(t, tt, s, card.ID)
	want := []struct {
		name        string
		status      cardResultStatus
		previewable bool
		image       bool
	}{
		{"pic.png", cardResultOK, true, true},
		{"page.html", cardResultOK, true, false},
		{"notes.md", cardResultOK, true, false},
		{"readme.txt", cardResultOK, true, false},
		{"doc.pdf", cardResultOK, true, false},
		{"data.zip", cardResultOK, false, false},
		{"missing.txt", cardResultMissing, false, false},
		{"secret.txt", cardResultOutside, false, false},
		{"secret.txt", cardResultOutside, false, false},
		{"link.txt", cardResultOutside, false, false},
		{"secret.txt", cardResultOutside, false, false},
		{"pic.png", cardResultOutside, false, false},
	}
	if len(files) != len(want) {
		t.Fatalf("got %d files, want %d: %+v", len(files), len(want), files)
	}
	for i, w := range want {
		f := files[i]
		if f.Name != w.name || f.Status != w.status || f.Previewable != w.previewable || f.Image != w.image {
			t.Errorf("file %d = %+v, want %+v", i, f, w)
		}
	}
	// An absolute path inside the project is allowed.
	absIn := writeCardResultFile(t, dir, "inside.txt", []byte("inside"))
	if got, status := resolveCardPath([]string{dir}, absIn); status != cardResultOK || !sameCardTestPath(got, absIn) {
		t.Fatalf("absolute inside path = %q, %v", got, status)
	}
	// A file in the task's own worktree output folder is allowed too.
	wtDir := filepath.Join(root, "worktree")
	writeCardResultFile(t, wtDir, "report.md", []byte("# worktree"))
	v := s.view("w1")
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "sess-wt", Title: "wt", Worktree: &worktree.Info{Name: "wt", Path: wtDir}})
	s.mu.Unlock()
	wtCard := board.Card{ID: "card-wt", Title: "副本成果", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Hand:        &board.Hand{Executors: []board.HandExec{{WorkspaceID: "w1", SessionID: "sess-wt"}}},
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"report.md"}}}
	setCardResultsPage(t, s, wtCard, nil)
	if fs := waitCardResults(t, tt, s, wtCard.ID); len(fs) != 1 || fs[0].Status != cardResultOK || fs[0].Name != "report.md" {
		t.Fatalf("worktree result = %+v", fs)
	}
}

func TestCardResultCardDetailAndMenu(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	taskPage(t, s, dir)
	outside := writeCardResultFile(t, root, "outside/secret.txt", []byte("secret"))
	writeCardResultFile(t, dir, "pic.png", chatTestPNG(t))
	writeCardResultFile(t, dir, "page.html", []byte("<h1>hi</h1>"))
	writeCardResultFile(t, dir, "notes.md", []byte("# notes"))
	writeCardResultFile(t, dir, "readme.txt", []byte("plain text"))
	writeCardResultFile(t, dir, "doc.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	writeCardResultFile(t, dir, "data.zip", []byte("PK\x03\x04"))
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Log("symlinks unavailable; link escape UI case skipped")
	}
	card := board.Card{ID: "card-results", Title: "整理交付材料", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "都做好了", Paths: []string{
			"pic.png", "page.html", "notes.md", "readme.txt", "doc.pdf", "data.zip",
			"missing.txt", "../outside/secret.txt", "link.txt",
		}}}
	setCardResultsPage(t, s, card, []app.Contact{{Home: s.App.Identity.ID, ID: "maker", Name: "小助手"}})
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	opened := make(chan string, 8)
	s.OpenPath = func(p string) error { opened <- p; return nil }
	copied := make(chan string, 4)
	s.CopyText = func(text string) { copied <- text }
	revealed := make(chan string, 4)
	s.Reveal = func(p string) { revealed <- p }
	waitCardResults(t, tt, s, card.ID)
	for _, name := range []string{"pic.png", "page.html", "notes.md", "readme.txt", "doc.pdf", "data.zip", "missing.txt", "secret.txt"} {
		if !tt.HasText(name) {
			t.Fatalf("missing file name %q in card results: %v", name, tt.Texts())
		}
	}
	if !tt.HasText("文件已不在") {
		t.Fatalf("missing file not marked: %v", tt.Texts())
	}
	if r, ok := tt.Find("pic.png"); !ok || r.H < 40 {
		t.Fatalf("image thumbnail row = %+v ok=%v", r, ok)
	}
	openPreview := func(name string) {
		t.Helper()
		before := webViews.Load()
		if err := tt.Click(name); err != nil {
			t.Fatal(err, tt.Texts())
		}
		until(t, tt, s, func() bool {
			return webViews.Load() > before && s.cardResults.viewer.open && !s.cardResults.viewer.loading
		})
		if !tt.HasText("当前环境不能内嵌预览") {
			t.Fatalf("viewer did not open for %s: %v", name, tt.Texts())
		}
		s.mu.Lock()
		s.closeCardViewer()
		s.mu.Unlock()
		tt.Frame()
	}
	for _, name := range []string{"pic.png", "page.html", "notes.md", "readme.txt", "doc.pdf"} {
		openPreview(name)
	}
	select {
	case p := <-opened:
		t.Fatalf("previewable file opened with default app: %s", p)
	default:
	}
	if err := tt.Click("用默认应用打开"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	select {
	case p := <-opened:
		if !sameCardTestPath(p, filepath.Join(dir, "data.zip")) {
			t.Fatalf("default open got %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("default app not opened for zip")
	}
	if got := webViews.Load(); got != 5 {
		t.Fatalf("webviews = %d, want 5", got)
	}
	if err := tt.Click("missing.txt"); err != nil {
		t.Fatal(err)
	}
	if notice := noticeOf(s); notice != "文件已不在" {
		t.Fatalf("missing notice = %q", notice)
	}
	if err := tt.Click("secret.txt"); err != nil {
		t.Fatal(err)
	}
	if notice := noticeOf(s); !strings.Contains(notice, "只能打开项目文件夹或任务产出目录里的文件") {
		t.Fatalf("outside notice = %q", notice)
	}
	if err := tt.Click("link.txt"); err != nil {
		t.Fatal(err)
	}
	if notice := noticeOf(s); !strings.Contains(notice, "只能打开项目文件夹或任务产出目录里的文件") {
		t.Fatalf("symlink notice = %q", notice)
	}
	// The row's menu is drawn in the window: its items are texts of the frame.
	if err := tt.RightClick("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	menu := tt.Texts()
	if !containsString(menu, "复制路径") || !containsString(menu, "在文件夹中显示") || !containsString(menu, "用默认应用打开") {
		t.Fatalf("result menu = %v", menu)
	}
	if err := tt.Click("复制路径"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-copied:
		if !sameCardTestPath(p, filepath.Join(dir, "notes.md")) {
			t.Fatalf("copied %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("copy path not called")
	}
	tt.Frame()
	if err := tt.RightClick("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("在文件夹中显示"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-revealed:
		if !sameCardTestPath(p, filepath.Join(dir, "notes.md")) {
			t.Fatalf("revealed %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reveal not called")
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func sameCardTestPath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func TestCardResultBotConversationCard(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "report.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	home := s.App.Identity.ID
	card := board.Card{ID: "card-bot-results", Title: "做报告", Assignee: "maker", Home: home,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "报告做好了", Paths: []string{"report.pdf"}}}
	ref := []byte(`{"cardId":"card-bot-results"}`)
	ct := app.Contact{Home: home, ID: "maker", Name: "小助手"}
	holdContacts(t, s)
	s.mu.Lock()
	s.bots.contacts = []app.Contact{ct}
	s.bots.board = []app.BoardItem{{Card: card, AssigneeName: ct.Name}}
	s.bots.convs = map[string]bots.Conversation{
		botPage(home, "maker"): {Messages: []bots.Message{{ID: "card-bot-results-1", From: "bot", Kind: "progress", Text: "报告做好了", Card: ref, TS: time.Now()}}},
	}
	s.page = botPage(home, "maker")
	s.mu.Unlock()
	tt.Frame()
	waitCardResults(t, tt, s, card.ID)
	if !tt.HasText("report.pdf") {
		t.Fatalf("bot card has no result file: %v", tt.Texts())
	}
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	if err := tt.Click("report.pdf"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		return webViews.Load() > 0 && s.cardResults.viewer.open && !s.cardResults.viewer.loading
	})
}

func TestCardResultArtifactsFallback(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	s.mu.Lock()
	v.tasks["sess-art"] = s.addTask(v, tasks.Task{ID: "sess-art", Title: "做网页"})
	s.mu.Unlock()
	home := s.App.Identity.ID
	card := board.Card{ID: "card-artifact", Title: "生成网页和文档", Assignee: "maker", Home: home,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Hand:        &board.Hand{Executors: []board.HandExec{{WorkspaceID: "w1", SessionID: "sess-art"}}},
		Deliverable: &board.Deliverable{Kind: "text", Summary: "写好了"}}
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "sess-art", SourceKey: "task:sess-art:file:report.md",
		Title: "报告", Kind: artifacts.KindMarkdown, OriginalFileName: "报告.md", Content: []byte("# 报告"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "other-task", SourceKey: "other", Title: "不该出现",
		Kind: artifacts.KindHTML, Content: []byte("<p>no</p>"),
	}); err != nil {
		t.Fatal(err)
	}
	setCardResultsPage(t, s, card, []app.Contact{{Home: home, ID: "maker", Name: "小助手"}})
	waitCardResults(t, tt, s, card.ID)
	if !tt.HasText("报告.md") {
		t.Fatalf("artifact file not listed: %v", tt.Texts())
	}
	if tt.HasText("不该出现") {
		t.Fatalf("unrelated artifact was guessed: %v", tt.Texts())
	}
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	if err := tt.Click("报告.md"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		return webViews.Load() > 0 && s.cardResults.viewer.open && !s.cardResults.viewer.loading
	})
	// Without matching artifacts and without named paths nothing is guessed.
	none := board.Card{ID: "card-no-results", Title: "没写成果", Assignee: "maker", Home: home,
		Origin: "me", State: board.Done, WorkspaceID: "w1"}
	setCardResultsPage(t, s, none, nil)
	if fs := waitCardResults(t, tt, s, none.ID); len(fs) != 0 {
		t.Fatalf("guessed files for card without artifacts: %+v", fs)
	}
}

func TestCardResultRemoteDevice(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	// Even a same-named local file must not be opened for a remote card.
	writeCardResultFile(t, dir, "report.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	card := board.Card{ID: "card-remote", Title: "另一台设备的卡片", Assignee: "maker", Home: "other-device",
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "在另一台做好了", Paths: []string{"report.pdf"}}}
	s.mu.Lock()
	s.remote.peers = []mesh.PeerStatus{{Peer: mesh.TrustedPeer{DeviceID: "other-device", DeviceName: "书房 Mac"}}}
	s.mu.Unlock()
	setCardResultsPage(t, s, card, []app.Contact{{Home: "other-device", ID: "maker", Name: "小助手"}})
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	opened := make(chan string, 1)
	s.OpenPath = func(p string) error { opened <- p; return nil }
	waitCardResults(t, tt, s, card.ID)
	if !tt.HasText("report.pdf") || !tt.HasText("书房 Mac") || !tt.HasText("这台设备不能直接打开") {
		t.Fatalf("remote card missing name or device: %v", tt.Texts())
	}
	if err := tt.Click("report.pdf"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if webViews.Load() != 0 {
		t.Fatal("remote card opened an in-app preview")
	}
	select {
	case p := <-opened:
		t.Fatalf("remote card opened local path %s", p)
	default:
	}
	if err := tt.RightClick("report.pdf"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if menu := tt.Texts(); containsString(menu, "复制路径") || containsString(menu, "在文件夹中显示") || containsString(menu, "用默认应用打开") {
		t.Fatalf("remote card offered a menu: %v", menu)
	}
}

func TestCardDeliverablePathsPersist(t *testing.T) {
	s, _ := newShell(t)
	home := s.App.Identity.ID
	card := board.Card{ID: "card-paths", Title: "带路径", Assignee: "maker", Home: home,
		Origin: "me", State: board.Done,
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"pic.png", "report.pdf"}}}
	if _, err := s.App.Board.Put(card); err != nil {
		t.Fatal(err)
	}
	got, err := s.App.Board.Get(card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Deliverable == nil || len(got.Deliverable.Paths) != 2 || got.Deliverable.Paths[0] != "pic.png" || got.Deliverable.Paths[1] != "report.pdf" {
		t.Fatalf("paths not persisted: %+v", got.Deliverable)
	}
}

// TestCardResultViewerHasHeight: the preview dialog's page area is tall
// enough to read in a large window, and does not run past a small one.
func TestCardResultViewerHasHeight(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "notes.md", []byte("# notes"))
	card := board.Card{ID: "card-height", Title: "看文件", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"notes.md"}}}
	setCardResultsPage(t, s, card, nil)
	// No page here: the viewer says so, in the page's place, which keeps
	// the dialog's height as a page would.
	waitCardResults(t, tt, s, card.ID)
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.cardResults.viewer.open && !s.cardResults.viewer.loading })
	body, ok := tt.Find("文件预览")
	if !ok {
		t.Fatalf("no page area: %v", tt.Texts())
	}
	// The page area is the dialog minus its title bar: a tall one to read
	// in, and all of it inside the window.
	if body.H < 300 || body.W < 800 {
		t.Fatalf("viewer too flat: body=%+v", body)
	}
	if body.Y < 0 || body.Y+body.H > 900 {
		t.Fatalf("viewer runs past the window: body=%+v", body)
	}
	// A small window: the dialog keeps to it, and still has a page.
	tt.SetSize(900, 420)
	tt.Frame()
	if body, ok = tt.Find("文件预览"); !ok {
		t.Fatal("no page area in the small window")
	}
	if body.Y < 0 || body.Y+body.H > 420 || body.H < 200 {
		t.Fatalf("viewer does not fit a small window: body=%+v", body)
	}
}

// TestCardResultListedOncePerChange: drawing reads the cache. The artifact
// index is read and the files stat'ed when a card is first listed, not on
// every frame and every card drawn; again only when the card changed or the
// window regained focus.
func TestCardResultListedOncePerChange(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	s.mu.Lock()
	v.tasks["sess-art"] = s.addTask(v, tasks.Task{ID: "sess-art", Title: "做网页"})
	s.mu.Unlock()
	writeCardResultFile(t, dir, "a.md", []byte("a"))
	writeCardResultFile(t, dir, "b.md", []byte("b"))
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "sess-art", SourceKey: "k1", Title: "报告", Kind: artifacts.KindMarkdown, Content: []byte("# 报告"),
	}); err != nil {
		t.Fatal(err)
	}
	home := s.App.Identity.ID
	// Two cards on the page: one listing artifacts, one naming files.
	named := board.Card{ID: "card-once", Title: "点了名", Assignee: "maker", Home: home, Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"a.md", "b.md"}}}
	setCardResultsPage(t, s, named, nil)
	waitCardResults(t, tt, s, named.ID)
	unnamed := board.Card{ID: "card-once-art", Title: "没点名", Assignee: "maker", Home: home, Origin: "me", State: board.Done, WorkspaceID: "w1",
		Hand:        &board.Hand{Executors: []board.HandExec{{WorkspaceID: "w1", SessionID: "sess-art"}}},
		Deliverable: &board.Deliverable{Kind: "text", Summary: "好了"}}
	s.mu.Lock()
	s.bots.board = []app.BoardItem{{Card: named, AssigneeName: "小助手"}, {Card: unnamed, AssigneeName: "小助手"}}
	s.mu.Unlock()
	// Draw each card in turn until both are listed.
	for _, id := range []string{"card-once-art", "card-once"} {
		s.mu.Lock()
		s.taskSel = "b:" + id
		s.mu.Unlock()
		waitCardResults(t, tt, s, id)
	}
	listed, inspected := s.cardResults.listed.Load(), s.cardResults.inspected.Load()
	if listed != 1 || inspected != 2 {
		t.Fatalf("first listing: listed=%d inspected=%d, want 1 and 2", listed, inspected)
	}
	// Many frames, both cards in turn: the disk is not read again.
	for i := 0; i < 30; i++ {
		s.mu.Lock()
		s.taskSel = "b:" + []string{"card-once", "card-once-art"}[i%2]
		s.mu.Unlock()
		tt.Frame()
	}
	if l, n := s.cardResults.listed.Load(), s.cardResults.inspected.Load(); l != listed || n != inspected {
		t.Fatalf("drawing read the disk again: listed %d -> %d, inspected %d -> %d", listed, l, inspected, n)
	}
	// The window regains focus: each card as it is next drawn is listed
	// afresh, once.
	s.WindowFocused()
	for _, id := range []string{"card-once", "card-once-art"} {
		s.mu.Lock()
		s.taskSel = "b:" + id
		s.mu.Unlock()
		waitCardResults(t, tt, s, id)
	}
	for i := 0; i < 10; i++ {
		s.mu.Lock()
		s.taskSel = "b:" + []string{"card-once", "card-once-art"}[i%2]
		s.mu.Unlock()
		tt.Frame()
	}
	if l, n := s.cardResults.listed.Load(), s.cardResults.inspected.Load(); l != listed+1 || n != inspected+2 {
		t.Fatalf("after focus listed=%d inspected=%d, want %d and %d", l, n, listed+1, inspected+2)
	}
	// The card's files changed: listed afresh for it alone.
	s.mu.Lock()
	named.Deliverable.Paths = []string{"a.md", "b.md", "c.md"}
	s.bots.board[0].Card = named
	s.taskSel = "b:card-once"
	s.mu.Unlock()
	if fs := waitCardResults(t, tt, s, "card-once"); len(fs) != 3 {
		t.Fatalf("changed card not listed afresh: %+v", fs)
	}
	for i := 0; i < 10; i++ {
		tt.Frame()
	}
	if n := s.cardResults.inspected.Load(); n != inspected+2+3 {
		t.Fatalf("changed card inspected %d files, want %d", n, inspected+2+3)
	}
}

// TestCardResultOpenRechecksNow: the listing is a cache; an action on a
// file resolves it as it is now. A file replaced by a program is not run.
func TestCardResultOpenRechecksNow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "notes.md", []byte("# notes"))
	card := board.Card{ID: "card-recheck", Title: "重查", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"notes.md"}}}
	setCardResultsPage(t, s, card, nil)
	waitCardResults(t, tt, s, card.ID)
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	opened := make(chan string, 4)
	s.OpenPath = func(p string) error { opened <- p; return nil }
	// The file became a program since the listing.
	writeCardResultFile(t, dir, "notes.md", []byte("#!/bin/sh\necho hi\n"))
	if err := os.Chmod(filepath.Join(dir, "notes.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if webViews.Load() != 0 {
		t.Fatal("a file turned program was previewed")
	}
	select {
	case p := <-opened:
		t.Fatalf("a file turned program was opened: %s", p)
	default:
	}
	if notice := noticeOf(s); !strings.Contains(notice, "这是程序或安装包") {
		t.Fatalf("notice = %q", notice)
	}
	// Gone since the listing: said so, no crash.
	writeCardResultFile(t, dir, "notes.md", []byte("# notes"))
	if err := os.Remove(filepath.Join(dir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	if notice := noticeOf(s); notice != "文件已不在" {
		t.Fatalf("missing notice = %q", notice)
	}
}

// TestCardResultRunningCardListsNothing: a card still working lists no
// results, as what it made so far may be half of them; one that delivered
// or ended does.
func TestCardResultRunningCardListsNothing(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	s.mu.Lock()
	v.tasks["sess-run"] = s.addTask(v, tasks.Task{ID: "sess-run", Title: "做网页"})
	s.mu.Unlock()
	if _, _, err := s.App.ArchiveArtifact(artifacts.AddInput{
		WorkspaceID: "w1", TaskID: "sess-run", SourceKey: "k1", Title: "半成品", Kind: artifacts.KindMarkdown, Content: []byte("# 半"),
	}); err != nil {
		t.Fatal(err)
	}
	writeCardResultFile(t, dir, "half.md", []byte("half"))
	home := s.App.Identity.ID
	hand := &board.Hand{Executors: []board.HandExec{{WorkspaceID: "w1", SessionID: "sess-run"}}}
	for _, c := range []board.Card{
		{ID: "c-run", Assignee: "maker", Home: home, State: board.Running, WorkspaceID: "w1", Hand: hand},
		{ID: "c-plan", Assignee: "maker", Home: home, State: board.Planning, WorkspaceID: "w1", Hand: hand},
		{ID: "c-queue", Assignee: "maker", Home: home, State: board.Queued, WorkspaceID: "w1", Hand: hand},
		{ID: "c-prop", Assignee: "maker", Home: home, State: board.Proposed, WorkspaceID: "w1"},
	} {
		if _, ok := s.cardResultQuery(&app.BoardItem{Card: c}); ok {
			t.Errorf("card %s in state %s would list results", c.ID, c.State)
		}
	}
	// Delivered, or ended: listed.
	for _, c := range []board.Card{
		{ID: "c-done", Assignee: "maker", Home: home, State: board.Done, WorkspaceID: "w1", Hand: hand},
		{ID: "c-fail", Assignee: "maker", Home: home, State: board.Failed, WorkspaceID: "w1", Hand: hand},
		{ID: "c-deliv", Assignee: "maker", Home: home, State: board.Running, WorkspaceID: "w1",
			Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"half.md"}}},
	} {
		if _, ok := s.cardResultQuery(&app.BoardItem{Card: c}); !ok {
			t.Errorf("card %s in state %s would not list results", c.ID, c.State)
		}
	}
	s.mu.Lock()
	s.bots.board = []app.BoardItem{{Card: board.Card{ID: "c-run", Assignee: "maker", Home: home, State: board.Running, WorkspaceID: "w1", Hand: hand}, AssigneeName: "小助手"}}
	s.taskSel = "b:c-run"
	s.mu.Unlock()
	tt := ui.NewTester(s.View, 1280, 900)
	for i := 0; i < 20; i++ {
		tt.Frame()
	}
	if tt.HasText("半成品") || tt.HasText("成果") {
		t.Fatalf("a running card listed results: %v", tt.Texts())
	}
	if s.cardResults.listed.Load() != 0 {
		t.Fatalf("a running card read the artifact index %d times", s.cardResults.listed.Load())
	}
}

// TestCardResultRunnableOnlyRevealed: a program, an installer or a script
// is listed with its name, says why, and offers only to show its folder;
// the click does not open or run it.
func TestCardResultRunnableOnlyRevealed(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "run.sh", []byte("echo hi"))
	writeCardResultFile(t, dir, "tool", []byte("ELF"))
	if err := os.Chmod(filepath.Join(dir, "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardResultFile(t, dir, "Setup.pkg", []byte("x"))
	writeCardResultFile(t, dir, "plain.sh.txt", []byte("not runnable: text"))
	// A bundle folder is a program by name.
	if err := os.MkdirAll(filepath.Join(dir, "Thing.app"), 0o700); err != nil {
		t.Fatal(err)
	}
	card := board.Card{ID: "card-run", Title: "可执行", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"run.sh", "tool", "Setup.pkg", "plain.sh.txt", "Thing.app"}}}
	setCardResultsPage(t, s, card, nil)
	files := waitCardResults(t, tt, s, card.ID)
	want := map[string]bool{"run.sh": true, "tool": true, "Setup.pkg": true, "plain.sh.txt": false, "Thing.app": true}
	if len(files) != len(want) {
		t.Fatalf("files = %+v", files)
	}
	for _, f := range files {
		if f.Runnable != want[f.Name] {
			t.Errorf("%s runnable = %t, want %t", f.Name, f.Runnable, want[f.Name])
		}
	}
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	opened := make(chan string, 4)
	s.OpenPath = func(p string) error { opened <- p; return nil }
	revealed := make(chan string, 4)
	s.Reveal = func(p string) { revealed <- p }
	for _, name := range []string{"run.sh", "tool", "Setup.pkg"} {
		if !tt.HasText(name) {
			t.Fatalf("%s not listed: %v", name, tt.Texts())
		}
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		select {
		case p := <-opened:
			t.Fatalf("%s was opened: %s", name, p)
		default:
		}
	}
	if webViews.Load() != 0 {
		t.Fatal("a program was previewed")
	}
	if !tt.HasText("这是程序或安装包") {
		t.Fatalf("no reason given: %v", tt.Texts())
	}
	// Its menu offers the folder and the path, never to open it.
	if err := tt.RightClick("run.sh"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	menu := tt.Texts()
	if containsString(menu, "用默认应用打开") || containsString(menu, "打开") {
		t.Fatalf("a program's menu offers to open it: %v", menu)
	}
	if err := tt.Click("在文件夹中显示"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-revealed:
		if !sameCardTestPath(p, filepath.Join(dir, "run.sh")) {
			t.Fatalf("revealed %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a program's folder was not shown")
	}
	// The .sh.txt is a text: opened in the window.
	if err := tt.Click("plain.sh.txt"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return webViews.Load() > 0 && s.cardResults.viewer.open && !s.cardResults.viewer.loading })
}

// TestCardResultFolderRevealsItself: a result that is a folder shows as
// one, and a click shows it in its folder rather than saying it is gone.
func TestCardResultFolderRevealsItself(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeCardResultFile(t, dir, "out/index.html", []byte("<h1>hi</h1>"))
	card := board.Card{ID: "card-dir", Title: "文件夹成果", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"out"}}}
	setCardResultsPage(t, s, card, nil)
	if fs := waitCardResults(t, tt, s, card.ID); len(fs) != 1 || !fs[0].Dir || fs[0].Status != cardResultOK {
		t.Fatalf("folder result = %+v", fs)
	}
	if !tt.HasText("out") || !tt.HasText("文件夹") {
		t.Fatalf("folder not shown as one: %v", tt.Texts())
	}
	var webViews atomic.Int32
	s.NewWebView = func() (*mygo.WebView, error) { webViews.Add(1); return nil, nil }
	revealed := make(chan string, 2)
	s.Reveal = func(p string) { revealed <- p }
	if err := tt.Click("out"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-revealed:
		if !sameCardTestPath(p, filepath.Join(dir, "out")) {
			t.Fatalf("revealed %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the folder was not shown")
	}
	tt.Frame()
	if webViews.Load() != 0 || tt.HasText("文件已不在") {
		t.Fatalf("folder said gone: %v", tt.Texts())
	}
	if err := tt.RightClick("out"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if menu := tt.Texts(); containsString(menu, "用默认应用打开") || containsString(menu, "打开") {
		t.Fatalf("a folder's menu offers to open it: %v", menu)
	}
}

// TestCardResultThumbnailFollowsTheFile: a picture made again at the same
// path shows its new thumbnail, not the one kept from before.
func TestCardResultThumbnailFollowsTheFile(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "pic.png", cardResultPNG(t, 255, 0, 0))
	card := board.Card{ID: "card-thumb", Title: "缩略图", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"pic.png"}}}
	setCardResultsPage(t, s, card, nil)
	files := waitCardResults(t, tt, s, card.ID)
	if len(files) != 1 || files[0].ModTime == "" {
		t.Fatalf("no mod time kept: %+v", files)
	}
	tt.Frame()
	red := s.thumbFileAt(filepath.Join(dir, "pic.png"), files[0].ModTime)
	if red == nil {
		t.Fatal("no thumbnail")
	}
	if s.thumbFileAt(filepath.Join(dir, "pic.png"), "other") == red {
		t.Fatal("a different mod time shares the cached picture")
	}
	// The file is made again: a later mod time, a new picture. The times are
	// set by hand, as two writes in one tick may share one.
	path := filepath.Join(dir, "pic.png")
	first := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, first, first); err != nil {
		t.Fatal(err)
	}
	s.WindowFocused()
	files = waitCardResults(t, tt, s, card.ID)
	red = s.thumbFileAt(path, files[0].ModTime)
	writeCardResultFile(t, dir, "pic.png", cardResultPNG(t, 0, 255, 0))
	later := first.Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	s.WindowFocused()
	files = waitCardResults(t, tt, s, card.ID)
	green := s.thumbFileAt(filepath.Join(dir, "pic.png"), files[0].ModTime)
	if green == nil || green == red || files[0].ModTime == "" {
		t.Fatalf("thumbnail not renewed: old=%v new=%v mod=%q", red, green, files[0].ModTime)
	}
}

// While a listing is worked out again (the window regained focus), the
// card's files stay up: they do not blink out for a frame.
func TestCardResultStaysUpWhileListedAgain(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	taskPage(t, s, dir)
	writeCardResultFile(t, dir, "a.md", []byte("a"))
	card := board.Card{ID: "card-stay", Title: "不闪", Assignee: "maker", Home: s.App.Identity.ID, Origin: "me", State: board.Done, WorkspaceID: "w1",
		Deliverable: &board.Deliverable{Kind: "files", Summary: "好了", Paths: []string{"a.md"}}}
	setCardResultsPage(t, s, card, nil)
	waitCardResults(t, tt, s, card.ID)
	it := app.BoardItem{Card: card}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cardResults.focusGen++
	if files := s.cardResultFiles(&it); len(files) != 1 || !s.cardResults.cache[card.ID].loading {
		t.Fatalf("files while listing again = %+v", files)
	}
}

func TestCardResultRunnableNames(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"a.AppleScript": true, "a.terminal": true, "a.inetloc": true, "a.lnk": true, "a.SCR": true,
		"a.html": false, "a.png": false, "a.docx": false} {
		if got := cardResultRunnable(name, info); got != want {
			t.Errorf("%s runnable = %t, want %t", name, got, want)
		}
	}
}
