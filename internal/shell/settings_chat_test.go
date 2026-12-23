package shell

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// saveChat sets chat settings and waits until they are on disk and read back.
func saveChat(t *testing.T, s *Shell, tt *ui.Tester, change func(*app.ChatOptions)) {
	t.Helper()
	s.mu.Lock()
	s.setChat(change)
	s.mu.Unlock()
	s.saves.pending.Wait()
	tt.Frame()
}

func endTurn(tk *taskView, status string, entries ...*events.Entry) {
	tk.session.Entries = append(tk.session.Entries, entries...)
	tk.session.Status = status
}

func TestChatSettingsSavedFromPage(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	s.prefs.tab = tabChatPage
	s.mu.Unlock()
	tt.Frame()
	for _, name := range []string{"发送键 " + modEnterName(), "执行中发的消息 插话", "发送后滚到最新", "标出新消息", "聊天内容宽度 宽", "改动的文件", "PR 和 CI 的变化"} {
		reveal(t, tt, name)
		if strings.Contains(name, " ") && !strings.Contains(name, "PR") {
			if err := tt.Click(name); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		} else {
			flipSwitch(t, s, tt, name)
		}
		tt.Frame()
	}
	want := app.ChatOptions{ModEnterSends: true, SteerFollowUps: true, KeepPlaceOnSend: true, MarkNew: true, Width: app.ChatWide, HideTurnFiles: true, HidePRNotices: true}
	s.saves.pending.Wait()
	st, err := s.App.Settings()
	got, _ := json.Marshal(st.Chat)
	if w, _ := json.Marshal(want); err != nil || string(got) != string(w) {
		t.Fatalf("saved %s, want %s (%v)", got, w, err)
	}
	// What a new window reads is what the conversations draw with.
	s.mu.Lock()
	s.settings = app.Settings{}
	s.mu.Unlock()
	s.reload()
	until(t, tt, s, func() bool { return s.chatPrefs().Width == app.ChatWide && s.chatPrefs().SteerFollowUps })
}

func TestChatSendKey(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	a.starting = true // what is sent waits in the queue
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Type("一")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(a.queued) != 1 {
		t.Fatalf("Enter did not send: %+v", a.queued)
	}
	saveChat(t, s, tt, func(o *app.ChatOptions) { o.ModEnterSends = true })
	tt.Click("消息")
	tt.Type("二")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(a.queued) != 1 || !strings.Contains(a.input, "\n") {
		t.Fatalf("Enter sent or broke no line: %q %+v", a.input, a.queued)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(a.queued) != 2 || a.input != "" {
		t.Fatalf("the combination did not send: %q %+v", a.input, a.queued)
	}
}

func TestChatFollowUpSteers(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	defer s.mu.Unlock()
	a.meta.Runtime = "codex"
	a.session.Status = "running"
	a.stopping = true // so that nothing is asked of a runtime
	s.followUpSend(v, a, "先排队", s.chatPrefs().SteerFollowUps)
	if len(a.queued) != 1 || a.pendingImmediate != "" {
		t.Fatalf("default: %+v %q", a.queued, a.pendingImmediate)
	}
	a.queued = nil
	s.settings.Chat.SteerFollowUps = true
	s.followUpSend(v, a, "甲", true)
	s.followUpSend(v, a, "乙", true)
	if a.pendingImmediate != "甲" || len(a.queued) != 1 || a.queued[0].text != "乙" {
		t.Fatalf("steer: now %q, after %+v", a.pendingImmediate, a.queued)
	}
}

func TestChatMarksNew(t *testing.T) {
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	show := func(id string) {
		s.mu.Lock()
		s.openTask(v, id)
		s.mu.Unlock()
		for range 4 {
			tt.Frame()
		}
	}
	arrive := func(key string) {
		s.mu.Lock()
		endTurn(a, "idle", &events.Entry{Kind: events.User, Key: "u" + key, Text: "问" + key}, &events.Entry{Kind: events.Assistant, Key: "r" + key, Text: "答" + key})
		s.mu.Unlock()
	}
	show("chat-b")
	arrive("1")
	show("chat-a")
	if tt.HasText("新消息") {
		t.Fatal("marked with the setting off")
	}
	saveChat(t, s, tt, func(o *app.ChatOptions) { o.MarkNew = true })
	show("chat-b")
	arrive("2")
	show("chat-a")
	line, ok := tt.Find("新消息")
	old, _ := tt.Find("答1")
	fresh, _ := tt.Find("问2")
	if !ok || line.Y < old.Y || line.Y > fresh.Y {
		t.Fatalf("line %v at %v, between %v and %v", ok, line, old, fresh)
	}
	show("chat-b")
	show("chat-a")
	if tt.HasText("新消息") {
		t.Fatal("still marked with nothing new")
	}
}

func TestChatTurnResults(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	endTurn(a, "idle",
		&events.Entry{Kind: events.Tool, Key: "w", ToolName: "write", Args: `{"path":"甲.txt","content":"一\n二"}`, Done: true, Result: "ok"},
		&events.Entry{Kind: events.Tool, Key: "p", ToolName: "bash", Args: `{"command":"gh pr create --fill"}`, Done: true, Result: "https://example.com/o/r/pull/12"},
		&events.Entry{Kind: events.Assistant, Key: "r", Text: "做完了"})
	s.mu.Unlock()
	// The command links the request, which reads its watch from disk once.
	until(t, tt, s, func() bool { return a.pr.linkURL != "" && !a.pr.busy })
	notice := func() {
		s.mu.Lock()
		a.pr.watch.Notices = []app.PRNotice{{Turn: 1, At: time.Now(), Text: "PR #12 · 检查通过"}}
		s.mu.Unlock()
		tt.Frame()
	}
	notice()
	if !tt.HasText("改动的文件") || !tt.HasText("PR #12 · 检查通过") || tt.HasText("已打开 PR #12") {
		t.Fatalf("defaults: files %v notice %v opened %v", tt.HasText("改动的文件"), tt.HasText("PR #12 · 检查通过"), tt.HasText("已打开 PR #12"))
	}
	saveChat(t, s, tt, func(o *app.ChatOptions) { o.HideTurnFiles, o.HidePRNotices, o.ShowOpenedPRs = true, true, true })
	notice()
	if tt.HasText("改动的文件") || tt.HasText("PR #12 · 检查通过") || !tt.HasText("已打开 PR #12") {
		t.Fatal("the turn's rows do not follow the settings")
	}
}

func TestChatLookFollowsSettings(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	endTurn(a, "idle", &events.Entry{Kind: events.Assistant, Key: "r", Text: "```chart\n{\"type\":\"bar\",\"title\":\"销量\",\"labels\":[\"甲\"],\"values\":[3]}\n```"})
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("销量") {
		t.Fatal("no chart by default")
	}
	saveChat(t, s, tt, func(o *app.ChatOptions) {
		o.PlainFigures, o.Width, o.CodeSize, o.ShowPlace = true, app.ChatNarrow, 18, true
	})
	tt.Frame()
	if _, ok := tt.Find("查看源码"); ok {
		t.Fatal("still draws the chart")
	}
	s.mu.Lock()
	md, look := a.md, s.lastChatLook()
	s.mu.Unlock()
	if look.chatW() != chatNarrowW || look.codeSize() != 18 {
		t.Fatalf("look: %v %v", look.chatW(), look.codeSize())
	}
	if got := md.Theme.CodeSize * md.Theme.FontSize; got < 17.9 || got > 18.1 {
		t.Fatalf("code in replies is %v px", got)
	}
}

// lastChatLook is the look the next frame draws with.
func (s *Shell) lastChatLook() *palette {
	pal := &palette{chatSize: 14, md: &markdown.Options{Theme: &markdown.Theme{}}}
	s.chatTheme(pal)
	return pal
}

func TestChatKeepsPlaceOnSend(t *testing.T) {
	s, tt := newShell(t)
	_, a, _ := taskDrafts(t, s, tt)
	s.mu.Lock()
	for i := range 40 {
		k := string(rune('a'+i%26)) + string(rune('0'+i/26))
		endTurn(a, "idle", &events.Entry{Kind: events.User, Key: "u" + k, Text: "问 " + k}, &events.Entry{Kind: events.Assistant, Key: "r" + k, Text: "答 " + k})
	}
	s.mu.Unlock()
	for _, keep := range []bool{true, false} {
		saveChat(t, s, tt, func(o *app.ChatOptions) { o.KeepPlaceOnSend = keep })
		tt.Frame()
		tt.Scroll(700, 300, 0, -1500)
		tt.Frame()
		tt.Frame()
		if !a.thread.away(&a.scroll) {
			t.Fatal("not scrolled up")
		}
		s.mu.Lock()
		s.startErr = "模拟启动失败"
		s.mu.Unlock()
		tt.Click("消息")
		tt.Type("接着做")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		tt.Frame()
		if away := a.thread.away(&a.scroll); away != keep {
			t.Fatalf("keep %v: away %v", keep, away)
		}
	}
}

func TestChatMarkdownRanges(t *testing.T) {
	pal := &palette{}
	text := "# 标题\n- **重** `码`\n```\n# 不是标题\n```"
	rs := []rune(text)
	heavy, at := []string{}, func(r ui.TextRange) string { return string(rs[r.Start:r.End]) }
	var colored []string
	for _, r := range markdownRanges(pal, ui.Hex("#123456"), text) {
		if r.Weight == 700 {
			heavy = append(heavy, at(r))
		} else if r.Color == ui.Hex("#123456") {
			colored = append(colored, at(r))
		}
	}
	if !slices.Equal(heavy, []string{"# 标题", "**重**"}) || !slices.Equal(colored, []string{"-", "`码`", "# 不是标题"}) {
		t.Fatalf("heavy %q colored %q", heavy, colored)
	}
	for _, odd := range []string{"", "#", "**", "`", "1.", "> ", "***", "``"} {
		markdownRanges(pal, ui.Color{}, odd) // none of them reads past its end
	}
}

// A conversation's title and the next message come from the model service.
func TestChatAsksModelService(t *testing.T) {
	asked := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The desktop can check reachability with a separate GET /.
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req struct{ Messages []struct{ Content string } }
		json.NewDecoder(r.Body).Decode(&req)
		answer := "补上测试"
		if strings.Contains(req.Messages[0].Content, "标题") {
			answer = "「修登录页」"
		}
		asked <- answer
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
	}))
	defer srv.Close()
	s, tt := newShell(t)
	v, a, _ := taskDrafts(t, s, tt)
	cr, err := s.App.Creds.AddCustom("测试", srv.URL, "openai-completions", "sk-test", "m")
	if err != nil {
		t.Fatal(err)
	}
	finish := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(a.session.Entries) == 1 {
			endTurn(a, "idle", &events.Entry{Kind: events.Assistant, Key: "r", Text: "改好了"})
		}
		s.askAfterTurn(v, a)
	}
	s.mu.Lock()
	a.meta.Runtime = alrt.KindIndex
	first := a.meta.Title
	s.settings.DefaultCredential = cr.ID
	s.mu.Unlock()
	finish()
	select {
	case got := <-asked:
		t.Fatalf("asked with both off: %s", got)
	case <-time.After(50 * time.Millisecond):
	}
	saveChat(t, s, tt, func(o *app.ChatOptions) { o.ModelTitles, o.SuggestPrompts = true, true })
	finish()
	until(t, tt, s, func() bool { return a.meta.Title == "修登录页" && a.chat.next.text == "补上测试" })
	if len(asked) != 2 {
		t.Fatalf("expected one title and one suggestion, got %d requests", len(asked))
	}
	<-asked
	<-asked
	if first == "修登录页" {
		t.Fatal("title was there before")
	}
	tt.Click("消息")
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if a.input != "补上测试" {
		t.Fatalf("Tab put in %q", a.input)
	}
	// A title the user gave stays.
	s.mu.Lock()
	s.renameTask(v, a, "我起的名字")
	s.mu.Unlock()
	finish()
	select {
	case <-asked:
		t.Fatal("asked twice for the same turn")
	case <-time.After(50 * time.Millisecond):
	}
	tt.Frame()
	if a.meta.Title != "我起的名字" {
		t.Fatalf("renamed to %q", a.meta.Title)
	}
}

func TestChatCodeSizeKeepsItsOptions(t *testing.T) {
	s, tt := newShell(t)
	saveChat(t, s, tt, func(o *app.ChatOptions) { o.CodeSize = 18 })
	base := &markdown.Options{Theme: &markdown.Theme{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	one, two := &palette{chatSize: 14, md: base}, &palette{chatSize: 14, md: base}
	s.chatTheme(one)
	s.chatTheme(two)
	if one.md != two.md || one.md == base {
		t.Fatal("the options are made again in every frame")
	}
}
