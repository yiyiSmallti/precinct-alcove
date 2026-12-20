package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/browserctl"
	"github.com/yiyiSmallti/precinct-alcove/internal/webnative"
)

// webPart draws one part of a browser pane on its own.
func webPart(s *Shell, draw func(*ui.Context, *palette)) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		s.mu.Lock()
		defer s.mu.Unlock()
		pal := useTheme(c, s.settings.Appearance)
		ui.Column(c).Fill().Children(func() { draw(c, pal) })
	}, 520, 700)
}

func clickWeb(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v in %v", err, tt.Texts())
	}
	tt.Frame()
}

// The Agent's real input looks like the user's to the page; what it downloads
// is still asked about.
func TestAgentsHandIsNotTheUsers(t *testing.T) {
	var g downloadGuard
	before := time.Now().Add(-time.Second)
	done := g.hand()
	during := time.Now()
	if !g.agentsHand(during) {
		t.Error("input being sent was taken for the user's")
	}
	done()
	if !g.agentsHand(during.Truncate(time.Millisecond)) || !g.agentsHand(time.Now()) {
		t.Error("input just sent was taken for the user's")
	}
	if g.agentsHand(before) || g.agentsHand(time.Now().Add(time.Second)) {
		t.Error("the user's hand was taken for the Agent's")
	}
}

func TestAgentAnswersDialogs(t *testing.T) {
	s, _ := newShell(t)
	tab := &browserTab{webTools: webTools{profile: &webProfile{}}}
	type answer struct {
		accept bool
		text   string
	}
	answers := make(chan answer, 4)
	ask := func(kind string) *webnative.Dialog {
		return &webnative.Dialog{Kind: kind, Message: "Sure?", Default: "x", Answer: func(ok bool, text string) { answers <- answer{ok, text} }}
	}
	if s.pageDialog(tab, ask("alert")) {
		t.Fatal("the user's dialog was taken")
	}
	acting := tab.downloads.acts()
	// A click that opens a dialog does not come back by itself.
	stuck := make(chan error, 1)
	v, err := tab.heeding(t.Context(), func(ctx context.Context) (any, error) {
		if !s.pageDialog(tab, ask("prompt")) {
			t.Error("the Agent's dialog was left to the user")
		}
		<-ctx.Done()
		stuck <- ctx.Err()
		return nil, ctx.Err()
	})
	acting()
	out, _ := v.(map[string]any)
	if info, _ := out["dialog"].(map[string]any); err != nil || info["kind"] != "prompt" || info["message"] != "Sure?" || info["default"] != "x" {
		t.Fatal(v, err)
	}
	if err := <-stuck; !errors.Is(err, context.Canceled) {
		t.Error("the command goes on behind the dialog")
	}
	if _, err := tab.heeding(t.Context(), func(context.Context) (any, error) { t.Error("ran behind a dialog"); return nil, nil }); err == nil {
		t.Error("no word of the open dialog")
	}
	if v, _ := tab.answerDialog(t.Context(), browserctl.Command{Action: "status"}); v.(map[string]any)["open"] != true {
		t.Error(v)
	}
	if _, err := tab.answerDialog(t.Context(), browserctl.Command{Action: "accept", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if a := <-answers; a != (answer{true, "hi"}) {
		t.Error(a)
	}
	if _, err := tab.answerDialog(t.Context(), browserctl.Command{Action: "dismiss"}); err == nil {
		t.Error("answered a dialog that is over")
	}
	// A page that goes does not leave its script waiting.
	tab.dialog.set(ask("confirm"))
	tab.dialog.drop()
	if a := <-answers; a.accept {
		t.Error("accepted for nobody")
	}
	if webnative.DialogsShow {
		return
	}
	tab.dialog.set(ask("prompt"))
	tt := webPart(s, func(c *ui.Context, pal *palette) { s.dialogBar(c, pal, tab) })
	tt.Frame()
	clickWeb(t, tt, "确定")
	if a := <-answers; a != (answer{true, "x"}) {
		t.Error("the user's answer:", a)
	}
}

func TestAgentTabsHaveNames(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	ws := v.ws.ID
	s.mu.Lock()
	s.browsers[ws] = &browserTab{title: "first"}
	s.extraWeb = map[string]*browserTab{ws + "|web:2": {title: "second"}}
	v.homeSide.tab(sideTab{kind: tabBrowser, id: "web:2"})
	s.mu.Unlock()
	call := func(op, page, label string) (any, error) {
		return s.ControlBrowser(t.Context(), ws, browserctl.Command{Op: op, Page: page, Label: label})
	}
	if _, err := call("tab_label", "web:2", " 后台 "); err != nil {
		t.Fatal(err)
	}
	if _, err := call("tab_label", "web", "后台"); err == nil {
		t.Error("two tabs of one name")
	}
	x, err := call("tab_show", "后台", "")
	if got, _ := x.(controlledTab); err != nil || got.Page != "web:2" || got.Label != "后台" || got.Title != "second" {
		t.Errorf("%+v %v", x, err)
	}
	s.mu.Lock()
	if got := s.tabTitle(sideTab{kind: tabBrowser, id: "web:2"}, v); got != "后台" {
		t.Errorf("the tab says %q", got)
	}
	s.mu.Unlock()
	if _, err := call("tab_label", "后台", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := call("tab_show", "后台", ""); err == nil {
		t.Error("the name is still there")
	}
}

func TestAgentClipboardIsAsked(t *testing.T) {
	s, _ := newShell(t)
	v := taskPage(t, s, t.TempDir())
	board, allow, asked := "旧内容", false, mygo.MessageOptions{}
	s.readClip = func() string { return board }
	s.writeClip = func(text string) { board = text }
	s.askUser = func(o mygo.MessageOptions) bool { asked = o; return allow }
	call := func(op, text string) (any, error) {
		return s.ControlBrowser(t.Context(), v.ws.ID, browserctl.Command{Op: op, Text: text})
	}
	if x, err := call("clipboard_read", ""); err == nil {
		t.Error("read without leave:", x)
	}
	if _, err := call("clipboard_write", "新内容"); err == nil || board != "旧内容" || !strings.Contains(asked.Detail, "新内容") {
		t.Error("written without leave:", board, asked.Detail)
	}
	allow = true
	if x, err := call("clipboard_read", ""); err != nil || x.(map[string]any)["text"] != "旧内容" {
		t.Error(x, err)
	}
	if _, err := call("clipboard_write", "新内容"); err != nil || board != "新内容" {
		t.Error(err, board)
	}
}

type fakeTransfer struct {
	calls chan string
	fail  bool
}

func (f *fakeTransfer) do(name string) error {
	f.calls <- name
	if f.fail {
		return errors.New("over")
	}
	return nil
}
func (f *fakeTransfer) Pause() error             { return f.do("pause") }
func (f *fakeTransfer) Resume() error            { return f.do("resume") }
func (f *fakeTransfer) Cancel() error            { return f.do("cancel") }
func (f *fakeTransfer) Progress() (int64, int64) { return 512 << 10, 2 << 20 }

func TestDownloadPauseResumeCancel(t *testing.T) {
	s, _ := newShell(t)
	tr := &fakeTransfer{calls: make(chan string, 8)}
	p := &webProfile{downloads: []webDownload{{path: "/d/a.zip", name: "a.zip", status: "正在下载", transfer: tr}}}
	tab := &browserTab{webTools: webTools{profile: p}}
	tt := webPart(s, func(c *ui.Context, pal *palette) { s.downloadRows(c, pal, tab) })
	until(t, tt, s, func() bool { return p.downloads[0].got > 0 })
	if !tt.HasText("25% · 512 KB / 2.0 MB") {
		t.Error(tt.Texts())
	}
	press := func(label, want string) {
		t.Helper()
		clickWeb(t, tt, label+" a.zip")
		if got := <-tr.calls; got != want {
			t.Fatalf("%s did %s", label, got)
		}
		until(t, tt, s, func() bool { return !p.downloads[0].busy })
	}
	press("暂停下载", "pause")
	if !p.downloads[0].paused || !tt.HasText("已暂停") {
		t.Error("not paused:", tt.Texts())
	}
	press("继续下载", "resume")
	press("取消下载", "cancel")
	s.downloadEnded(tab, "/d/a.zip", webnative.ErrCanceled)
	until(t, tt, s, func() bool { return p.downloads[0].status == "已取消" })
	if _, ok := tt.Find("暂停下载 a.zip"); ok {
		t.Error("a download that is over can be paused")
	}
	// One whose page went while it was paused cannot go on.
	p.downloads[0] = webDownload{path: "/d/b.zip", name: "b.zip", status: "正在下载", transfer: tr, paused: true}
	tr.fail = true
	tt.Frame()
	clickWeb(t, tt, "继续下载 b.zip")
	until(t, tt, s, func() bool { return strings.HasPrefix(p.downloads[0].status, "下载中断") })
}

// browser_download hears of its file however the download ends.
func TestDownloadListeners(t *testing.T) {
	var g downloadGuard
	done := make(chan error, 1)
	stop := g.listen("/t/file", done)
	g.finish("/t/other", nil)
	g.finish("/t/file", webnative.ErrCanceled)
	g.finish("/t/file", nil)
	if err := <-done; !errors.Is(err, webnative.ErrCanceled) {
		t.Error(err)
	}
	stop()
	g.finish("/t/file", nil)
	if len(done) != 0 {
		t.Error("heard after it stopped listening")
	}
}

func TestNetworkPanelCoversSecrets(t *testing.T) {
	for name, want := range map[string]bool{"Authorization": true, "Cookie": true, "set-cookie": true, "X-Api-Key": true, "X-CSRF-Token": true,
		"Proxy-Authorization": true, "Location": true, "Content-Type": false, "Accept": false, "Content-Location": false, "Server": false} {
		if secretHeader(name) != want {
			t.Error(name)
		}
	}
	s, _ := newShell(t)
	r := webnative.Request{ID: "1", URL: "https://a.test/x?code=hunter2", Method: "GET", Status: 200, MIME: "application/json", Took: 12 * time.Millisecond, Size: 2048,
		Sent: []webnative.Header{{Name: "Authorization", Value: "Bearer hunter3"}, {Name: "Accept", Value: "text/any"}}, Received: []webnative.Header{{Name: "X-Reply", Value: "yes"}}}
	tab := &browserTab{webTools: webTools{panel: "network", net: networkPanel{on: true, early: true, list: []webnative.Request{r}}}}
	tt := webPart(s, func(c *ui.Context, pal *palette) { s.networkRows(c, pal, tab) })
	tt.Frame()
	all := func() string { return strings.Join(tt.Texts(), "\n") }
	if strings.Contains(all(), "hunter") {
		t.Error("the list shows a secret:", all())
	}
	clickWeb(t, tt, "GET · 200 · 12 ms · 2 KB · https://a.test/x")
	if text := all(); strings.Contains(text, "hunter") || !strings.Contains(text, "text/any") || !strings.Contains(text, "yes") {
		t.Error("details:", text)
	}
	clickWeb(t, tt, "显示 Authorization")
	if text := all(); !strings.Contains(text, "hunter3") || strings.Contains(text, "hunter2") {
		t.Error("after asking for one:", text)
	}
	clickWeb(t, tt, "返回列表")
	if tab.net.open != "" {
		t.Error("still open")
	}
	// What was shown does not stay shown, and the panel outlives a reload.
	tab.resetTools()
	if tab.panel != "network" || !tab.net.fresh || tab.net.shown != nil || tab.net.list != nil {
		t.Errorf("%+v", tab.net)
	}
}

func TestChunks(t *testing.T) {
	text := strings.Repeat("行\n", 3000) + strings.Repeat("长", 5000)
	parts := chunks(text, 4096)
	for _, p := range parts {
		if len(p) > 4096 || strings.ToValidUTF8(p, "") != p {
			t.Fatal("a bad piece of", len(p))
		}
	}
	if joined := strings.Join(parts, ""); strings.ReplaceAll(joined, "\n", "") != strings.ReplaceAll(text, "\n", "") {
		t.Error("text was lost")
	}
}

func TestImportCookies(t *testing.T) {
	s, tt := browserSettingsPage(t)
	file := filepath.Join(t.TempDir(), "cookies.json")
	s.PickCookies = func() (string, error) { return file, nil }
	var set []mygo.Cookie
	s.setCookie = func(scope string, c mygo.Cookie) error {
		if scope != "" {
			t.Error("into", scope)
		}
		if c.Name == "bad" {
			return errors.New("refused")
		}
		set = append(set, c)
		return nil
	}
	in := &s.browserUI.cookies
	idle := func() bool { return in.busy == "" }
	tt.Frame()
	if err := os.WriteFile(file, []byte("<html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	clickWeb(t, tt, "从文件导入登录")
	until(t, tt, s, idle)
	if in.problem == "" || in.name != "" {
		t.Fatalf("%+v", in)
	}
	if err := os.WriteFile(file, []byte(`[{"name":"sid","value":"hunter2","domain":".a.test","secure":true},{"name":"bad","value":"1","domain":"a.test"},{"name":"o","value":"2","domain":"b.test"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	clickWeb(t, tt, "从文件导入登录")
	until(t, tt, s, func() bool { return in.name != "" })
	if len(set) != 0 {
		t.Fatal("imported before the user confirmed")
	}
	if text := strings.Join(tt.Texts(), "\n"); strings.Contains(text, "hunter2") || !strings.Contains(text, "a.test、b.test") || !strings.Contains(text, "共享配置档") {
		t.Error(text)
	}
	s.mu.Lock()
	in.filter = "a.test"
	s.mu.Unlock()
	tt.Frame()
	clickWeb(t, tt, "确认导入登录")
	until(t, tt, s, func() bool { return in.result != "" })
	if len(set) != 1 || set[0].Name != "sid" || set[0].Domain != ".a.test" || !strings.Contains(in.result, "1 条") {
		t.Errorf("%+v %+v", set, in)
	}
	if in.name != "" || len(in.file.Cookies) != 0 {
		t.Error("the cookies are still held")
	}
	for _, tool := range browserctl.Tools() {
		if strings.Contains(tool["name"].(string), "import") {
			t.Error("the Agent can import:", tool["name"])
		}
	}
}
