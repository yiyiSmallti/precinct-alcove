package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
)

// download has a page start one, as the web view does, and is the path it is
// written to, "" when it was refused at once.
func (s *Shell) download(tab *browserTab, to string) string {
	e := &mygo.DownloadEvent{URL: "https://a.test/" + filepath.Base(to), SuggestedName: filepath.Base(to), Path: to}
	s.startDownload(tab, e)
	if e.DefaultPrevented() {
		return ""
	}
	return e.Path
}

func downloadSettled(t *testing.T, s *Shell, tab *browserTab, status string) webDownload {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		item := tab.profile.downloads[0]
		s.mu.Unlock()
		if strings.HasPrefix(item.status, status) {
			return item
		}
		if time.Now().After(deadline) {
			t.Fatalf("%+v, want %s", item, status)
		}
	}
}

// A download after a command of the Agent's, whichever it was, reaches the
// user's folder only once they allow it. The user's own are never asked about.
func TestAgentDownloadIsAsked(t *testing.T) {
	s := New(nil)
	t.Cleanup(s.dropBrowserTemp)
	tab := &browserTab{webTools: webTools{profile: &webProfile{}}}
	s.browsers["w"] = tab
	folder := t.TempDir()
	answers, asked := make(chan bool), make(chan string, 1)
	var touched time.Time
	s.touched = func(*browserTab) time.Time { return touched }
	s.askUser = func(o mygo.MessageOptions) bool { asked <- o.Detail; return <-answers }
	empty := func(when string) {
		t.Helper()
		if list, _ := os.ReadDir(folder); len(list) != 0 {
			t.Fatalf("%s: %v in the user's folder", when, list)
		}
	}
	to := func(name string) string { return filepath.Join(folder, name) }

	if got := s.download(tab, to("mine")); got != to("mine") {
		t.Fatalf("the user's download went to %q", got)
	}

	// A click, and a download a while after it ended.
	tab.downloads.acts()()
	tab.downloads.from = tab.downloads.from.Add(-time.Minute)
	tab.downloads.to = tab.downloads.to.Add(-time.Minute)
	part := s.download(tab, to("a.zip"))
	if part == "" || part == to("a.zip") {
		t.Fatalf("the Agent's download goes to %q", part)
	}
	if detail := <-asked; !strings.Contains(detail, to("a.zip")) || !strings.Contains(detail, "https://a.test/a.zip") {
		t.Errorf("asked about %q", detail)
	}
	if out := tab.downloads.report(map[string]any{}).(map[string]any); !strings.Contains(out["downloads"].([]string)[0], "等用户确认") {
		t.Errorf("the Agent was told %v", out)
	}
	if err := os.WriteFile(part, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !tab.downloads.finish(part, nil) {
		t.Fatal("not a held download")
	}
	empty("before the answer")
	answers <- true
	if item := downloadSettled(t, s, tab, "已完成"); item.path != to("a.zip") || !item.done {
		t.Fatalf("%+v", item)
	}
	if b, _ := os.ReadFile(to("a.zip")); string(b) != "data" {
		t.Fatalf("kept %q", b)
	}
	os.Remove(to("a.zip"))

	// Refused, with a second one that had started by then.
	part = s.download(tab, to("b.zip"))
	<-asked
	second := s.download(tab, to("c.zip"))
	answers <- false
	downloadSettled(t, s, tab, "已拦下") // the second, after the first
	os.MkdirAll(filepath.Dir(second), 0o700)
	os.WriteFile(second, []byte("data"), 0o600)
	tab.downloads.finish(part, nil)
	tab.downloads.finish(second, nil)
	empty("refused")
	for _, p := range []string{part, second} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s stayed", p)
		}
	}
	if out := tab.downloads.report(map[string]any{}).(map[string]any); !strings.Contains(strings.Join(out["downloads"].([]string), "\n"), "没有允许下载「b.zip」") {
		t.Errorf("the Agent was told %v", out)
	}

	// The user clicked since: theirs, no question.
	touched = time.Now()
	part = s.download(tab, to("d.zip"))
	os.WriteFile(part, []byte("mine"), 0o600)
	tab.downloads.finish(part, nil)
	downloadSettled(t, s, tab, "已完成")
	if b, _ := os.ReadFile(to("d.zip")); string(b) != "mine" {
		t.Fatalf("kept %q", b)
	}
	if out := tab.downloads.report(map[string]any{}).(map[string]any); out["downloads"] != nil {
		t.Errorf("the Agent hears of the user's download: %v", out)
	}

	// The one browser_download was allowed to take, and only that.
	tab.downloads.acts()()
	taken := false
	tab.downloads.expect(func(e *mygo.DownloadEvent) bool {
		if taken {
			return false
		}
		taken, e.Path = true, "/claimed"
		return true
	})
	if got := s.download(tab, to("e")); got != "/claimed" {
		t.Fatalf("browser_download got %q", got)
	}
	if got := s.download(tab, to("f")); got == to("f") || got == "/claimed" {
		t.Fatalf("a second download went to %q", got)
	}
	<-asked
	answers <- false
	downloadSettled(t, s, tab, "已拦下")
	tab.downloads.expect(nil)

	// Taken over, and handed back: the user's until the Agent acts again.
	s.mu.Lock()
	s.holdBrowser("w", tab, true)
	s.mu.Unlock()
	if got := s.download(tab, to("g")); got != to("g") {
		t.Fatalf("a download of the user's went to %q", got)
	}
}

func TestDownloadOwner(t *testing.T) {
	at := func(sec int) time.Time { return time.Unix(int64(1000+sec), 0) }
	for _, c := range []struct {
		name        string
		touched     time.Time
		from, start int
		mine        bool
	}{
		{"never touched", time.Time{}, 0, 5, false},
		{"touched before the Agent", at(-1), 0, 5, false},
		{"touched since", at(4), 0, 5, true},
		{"touched long before it started", at(4), 0, 60, false},
		{"touched after it started", at(6), 0, 5, false},
	} {
		if got := usersDownload(c.touched, at(c.from), at(c.start)); got != c.mine {
			t.Errorf("%s: the user's %v", c.name, got)
		}
	}
	var g downloadGuard
	if _, agents := g.agents(time.Now()); agents {
		t.Error("the Agent did nothing yet")
	}
	end := g.acts()
	if _, agents := g.agents(time.Now().Add(time.Hour)); !agents {
		t.Error("a command still runs")
	}
	end()
	if _, agents := g.agents(time.Now().Add(agentLately + time.Minute)); agents {
		t.Error("the Agent's long ago")
	}
	for _, c := range []struct {
		c    browserctl.Command
		acts bool
	}{
		{browserctl.Command{Op: "click"}, true}, {browserctl.Command{Op: "find"}, true}, {browserctl.Command{Op: "mouse_click"}, true},
		{browserctl.Command{Op: "keypress"}, true}, {browserctl.Command{Op: "goto"}, true}, {browserctl.Command{Op: "tab_create"}, true},
		{browserctl.Command{Op: "eval"}, true}, {browserctl.Command{Op: "download"}, true}, {browserctl.Command{Op: "wait", Fn: "go()"}, true},
		{browserctl.Command{Op: "wait"}, false}, {browserctl.Command{Op: "snapshot"}, false},
	} {
		if actsOnPage(c.c) != c.acts {
			t.Errorf("%s acts: %v", c.c.Op, !c.acts)
		}
	}
}

// A page closed or moved while a download of it waits leaves nothing behind.
func TestHeldDownloadPageGone(t *testing.T) {
	s := New(nil)
	t.Cleanup(s.dropBrowserTemp)
	tab := &browserTab{webTools: webTools{profile: &webProfile{}}}
	s.touched = func(*browserTab) time.Time { return time.Time{} }
	s.askUser = func(mygo.MessageOptions) bool { return true }
	tab.downloads.acts()()
	folder := t.TempDir()
	part := s.download(tab, filepath.Join(folder, "a"))
	downloadSettled(t, s, tab, "正在下载")
	next := &browserTab{}
	s.inherit("w", next, tab)
	downloadSettled(t, s, tab, "下载失败")
	if _, err := os.Stat(filepath.Dir(part)); err == nil {
		t.Error("the temporary folder stayed")
	}
	if _, agents := next.downloads.agents(time.Now()); !agents {
		t.Error("the page moved out of the Agent's hands")
	}
}

func TestSaveHeldKeepsFiles(t *testing.T) {
	dir := t.TempDir()
	part, to := filepath.Join(dir, "part"), filepath.Join(dir, "a.txt")
	os.WriteFile(to, []byte("old"), 0o600)
	os.WriteFile(part, []byte("new"), 0o600)
	path, err := saveHeld(part, to)
	old, _ := os.ReadFile(to)
	if b, _ := os.ReadFile(path); err != nil || path != filepath.Join(dir, "a (2).txt") || string(b) != "new" || string(old) != "old" {
		t.Fatalf("%s %q %q %v", path, b, old, err)
	}
}

// Pages saved as PDF go as Alcove quits, and a crash's after a while.
func TestBrowserTempIsDeleted(t *testing.T) {
	s := New(nil)
	v, err := s.savePDF(func(mygo.PDFOptions) ([]byte, error) { return []byte("%PDF"), nil })
	if err != nil {
		t.Fatal(err)
	}
	path := v.(map[string]string)["path"]
	if b, _ := os.ReadFile(path); string(b) != "%PDF" {
		t.Fatalf("%q", b)
	}
	s.HangUpTerminals()
	if _, err := os.Stat(filepath.Dir(filepath.Dir(path))); err == nil {
		t.Error("the page stayed")
	}
	tmp := t.TempDir()
	old, fresh, other := filepath.Join(tmp, browserTempName+"1"), filepath.Join(tmp, browserTempName+"2"), filepath.Join(tmp, "other")
	past := time.Now().Add(-2 * browserTempAge)
	for _, p := range []string{old, fresh, other} {
		os.Mkdir(p, 0o700)
		if p != fresh {
			os.Chtimes(p, past, past)
		}
	}
	sweepBrowserTemp(tmp)
	if list, _ := os.ReadDir(tmp); len(list) != 2 || list[0].Name() != filepath.Base(fresh) {
		t.Fatalf("left %v", list)
	}
}

// What may hold a sign-in is asked about before it is read.
func TestBrowserAsksBeforeSecrets(t *testing.T) {
	for _, op := range []string{"cookie_get", "storage_local_get", "storage_session_get"} {
		if message, _ := browserQuestion(browserctl.Command{Op: op, Key: "token"}); !strings.Contains(message, "登录凭证") {
			t.Errorf("%s: %q", op, message)
		}
	}
	if message, _ := browserQuestion(browserctl.Command{Op: "snapshot"}); message != "" {
		t.Errorf("snapshot: %q", message)
	}
}

// The page comes up as the Agent begins, and no more while it goes on.
func TestAgentLeavesTheColumn(t *testing.T) {
	q, st := &browserQueue{}, &sideState{}
	place := func(op string, lately bool) {
		q.place(st, browserctl.Command{Op: op}, "web", false, lately)
	}
	place("goto", false)
	if f := st.front(); f == nil || f.id != "web" {
		t.Fatal("the page did not come up")
	}
	st.tab(sideTab{kind: tabChanges, id: "other"})
	st.hide()
	place("click", true)
	place("goto", true)
	if st.front().id != "other" || !st.folded {
		t.Fatal("the Agent took the column back")
	}
	place("tab_switch", true)
	if st.front().id != "web" || st.folded {
		t.Fatal("tab_switch did not bring the page up")
	}
}
