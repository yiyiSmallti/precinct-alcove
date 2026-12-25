package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func chatApp(t *testing.T) *App {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Node: "node", IndexBin: "index", Secrets: &credentials.MemorySecrets{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// Index drops a tool name it does not know without a word, so the names are
// its own (connectortasks_e2e_test.go asks the real one).
func TestChatToolsAreTheBotsOwn(t *testing.T) {
	for _, tc := range []struct {
		name, goos      string
		allowed         []string
		tools, brainSet string
	}{
		{"Index", "darwin", indexTools, "ask_user_question read glob grep web_search web_fetch", ""},
		{"Index on Windows", "windows", indexTools, "ask_user_question read glob grep web_search web_fetch", ""},
		{"the coding bot", "darwin", []string{"web_search", "web_fetch", "memory_*", "card_*", "code_task"}, "ask_user_question read glob grep web_search web_fetch", "memory_* card_* code_task"},
		{"patterns and real names", "darwin", []string{"web_*", "read", "edit"}, "ask_user_question read glob grep edit web_search web_fetch", ""},
		{"a bot with hands", "darwin", []string{"write", "edit", "bash"}, "ask_user_question read glob grep write edit bash", ""},
		{"a bot with hands on Windows", "windows", []string{"write", "edit", "bash"}, "ask_user_question read glob grep write edit", "bash"},
		{"no whitelist", "darwin", nil, "ask_user_question read glob grep", ""},
	} {
		tools, rest := chatTools(tc.allowed, tc.goos)
		if strings.Join(tools, " ") != tc.tools || strings.Join(rest, " ") != tc.brainSet {
			t.Errorf("%s: %v, brain %v", tc.name, tools, rest)
		}
	}
}

// Index's external chat reads and searches, and hands anything that changes
// files or runs commands to her brain with bot_task.
func TestIndexChatLeavesHandsToTheBrain(t *testing.T) {
	a := chatApp(t)
	b, err := a.chatBot(bots.IndexID)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"write", "edit", "bash"} {
		if slices.Contains(b.tools, bad) {
			t.Errorf("Index still has %s: %v", bad, b.tools)
		}
	}
	for _, want := range []string{"ask_user_question", "read", "glob", "grep", "web_search", "web_fetch"} {
		if !slices.Contains(b.tools, want) {
			t.Errorf("Index lost %s: %v", want, b.tools)
		}
	}
	if got := ChatCommands(); got != (runtime.GOOS == "darwin") {
		t.Fatalf("ChatCommands = %v on %s", got, runtime.GOOS)
	}
	prompt := b.prompt(true, true)
	for _, want := range []string{chatTaskTool, "不能改文件或运行命令"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("Index's prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, bad := range []string{"改文件、运行命令和上网"} {
		if strings.Contains(prompt, bad) {
			t.Errorf("Index's prompt still claims %q:\n%s", bad, prompt)
		}
	}
}

// Everywhere an external chat works lies inside the folders the owner's
// setting about bot memory keeps apart, and opens nothing but its own.
func TestChatsKeepOutOfOtherBotsMemory(t *testing.T) {
	a := chatApp(t)
	b, err := a.chatBot("code")
	if err != nil {
		t.Fatal(err)
	}
	index, err := a.chatBot(bots.IndexID)
	if err != nil {
		t.Fatal(err)
	}
	if !within(b.dir, filepath.Join(a.Layout.Root, "bots")) || index.dir != filepath.Join(a.Layout.Root, "bot") {
		t.Fatal(b.dir, index.dir)
	}
	for _, dir := range []string{b.dir, index.dir, filepath.Join(b.dir, ".alcove-chats", "members")} {
		p := a.botMemoryPolicy(t.Context(), Settings{}, dir, true)
		if !p.Enabled() || p.Shared || p.Own != dir || !slices.Equal(p.Roots, a.botBrainRoots()) {
			t.Fatalf("%s: %+v", dir, p)
		}
	}
}

func TestChatSkillsAndPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	a := chatApp(t)
	put := func(dir, name, front string) {
		t.Helper()
		dir = filepath.Join(dir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n"+front+"\n---\n做法"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bot, err := a.PutBot(bots.Def{ID: "writer", Name: "写手", Source: bots.SourceSelf, Skills: []string{"skills/brief", "../escape"}, Tools: []string{"web_search", "memory_*"}}, "你是写手")
	if err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(bot.Dir, "skills"), "brief", "description: 写简报")
	put(filepath.Join(bot.Dir, ".dsh", "skills"), "brief", "description: 同名的另一个")
	put(filepath.Join(bot.Dir, ".dsh", "skills"), "weekly", "description: 写周报")
	put(filepath.Join(bot.Dir, ".dsh", "skills"), "manual", "description: 手动\ndisable-model-invocation: true")
	put(filepath.Join(os.Getenv("HOME"), ".agents", "skills"), "shared", "description: 共享的")
	b, err := a.chatBot("writer")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range b.skills {
		names = append(names, s.Name+":"+s.Description)
	}
	if got := strings.Join(names, " "); got != "brief:写简报 weekly:写周报 shared:共享的" {
		t.Fatal(got)
	}
	text := b.prompt(true, true)
	for _, want := range []string{"你是写手", bot.Dir, filepath.Join(bot.Dir, "skills", "brief", "SKILL.md"), "memory_*", chatTaskTool} {
		if !strings.Contains(text, want) {
			t.Errorf("the owner's prompt lacks %q:\n%s", want, text)
		}
	}
	if text = b.prompt(true, false); strings.Contains(text, chatTaskTool) || !strings.Contains(text, "Index 助手") {
		t.Error("promises a brain that does not run")
	}
	if text = b.prompt(false, false); strings.Contains(text, bot.Dir) || strings.Contains(text, "简报") || !strings.Contains(text, "不是本人") {
		t.Errorf("a member is told of the owner's things:\n%s", text)
	}
}

// A runtime other threads are using is waited for, not reported as a fault of
// the bot.
func TestChatWaitsForABusyRuntime(t *testing.T) {
	n := 0
	want := &alrt.Process{}
	p, err := whenFree(t.Context(), func() (*alrt.Process, error) {
		switch n++; n {
		case 1:
			return nil, &alrt.BusyRestart{Why: "插件包已变更"}
		case 2:
			return nil, alrt.ErrRestarted
		}
		return want, nil
	})
	if p != want || err != nil || n != 3 {
		t.Fatal(p, err, n)
	}
	broken := errors.New("no credential")
	if _, err = whenFree(t.Context(), func() (*alrt.Process, error) { return nil, broken }); err != broken {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err = whenFree(ctx, func() (*alrt.Process, error) { return nil, &alrt.BusyRestart{} }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("没有因停止而结束：", err)
	}
}

func TestChatTaskNews(t *testing.T) {
	c := board.Card{Title: "修登录页"}
	for _, tc := range []struct {
		state, question string
		what, says      string
	}{
		{board.Queued, "", "", ""},
		{board.Running, "", "", ""},
		{board.Waiting, "哪个分支？", "question:哪个分支？", "哪个分支"},
		{board.AwaitingStart, "", board.AwaitingStart, "开工"},
		{board.Done, "", board.Done, "https://example.com/pr/1"},
		{board.Failed, "", board.Failed, "测试没过"},
		{board.Cancelled, "", board.Cancelled, "已取消"},
	} {
		c.State, c.Question, c.Note = tc.state, tc.question, "测试没过"
		c.Deliverable = &board.Deliverable{Kind: "pr", Summary: "PR 1", URL: "https://example.com/pr/1"}
		what, text := chatTaskNews(c)
		if what != tc.what || !strings.Contains(text, tc.says) || (what == "") != (text == "") {
			t.Errorf("%s: %q %q", tc.state, what, text)
		}
	}
}

// Only the owner's running chat with that very bot may hand work on, and
// only a task of its own thread can be answered.
func TestChatTasksBelongToTheOwnersThread(t *testing.T) {
	a := chatApp(t)
	var mine []string
	turn := connectors.Turn{Bot: "code", Session: "s", Owner: true, Follow: func(id string) { mine = append(mine, id) }, Tasks: func() []string { return mine }}
	call := func(target, method, params string) (bool, string, error) {
		v, err := a.pluginChan.Request(t.Context(), &hostipc.Attachment{Target: target}, method, json.RawMessage(params))
		if err != nil {
			return false, "", err
		}
		r := v.(map[string]any)
		return r["ok"].(bool), r["text"].(string), nil
	}
	const ask = `{"session":"s","title":"修登录页","body":"按钮点不动"}`
	if _, _, err := call(chatBotOwner+"code", chatTaskTool, ask); err == nil {
		t.Fatal("no chat is running")
	}
	set := func(x connectors.Turn) { a.ChatLinks.active.Store(reviewKey{"rt", "s"}, x) }
	member := turn
	member.Owner = false
	set(member)
	if _, _, err := call(chatBotOwner+"code", chatTaskTool, ask); err == nil {
		t.Fatal("a member handed work on")
	}
	set(turn)
	if _, _, err := call(chatBotOwner+"maker", chatTaskTool, ask); err == nil {
		t.Fatal("another bot's chat handed work on")
	}
	if _, _, err := call(chatBotOwner+"code", "file.open", ask); err == nil {
		t.Fatal("an unknown method was served")
	}
	if ok, text, err := call(chatBotOwner+"code", chatTaskTool, ask); ok || err != nil || !strings.Contains(text, "没有运行") || len(mine) != 0 {
		t.Fatal("a task nobody will do was taken:", ok, text, err)
	}

	c, err := a.CreateCard(t.Context(), CardInput{Title: "修登录页", Assignee: "code"})
	if err != nil {
		t.Fatal(err)
	}
	answer := `{"session":"s","id":"` + c.ID + `","text":"main"}`
	if ok, _, _ := call(chatBotOwner+"code", chatAnswerTool, answer); ok {
		t.Fatal("answered a card of elsewhere")
	}
	mine = []string{c.ID}
	if ok, _, _ := call(chatBotOwner+"code", chatAnswerTool, answer); ok {
		t.Fatal("answered a card that asks nothing")
	}
	if _, err = a.Board.Update(c.ID, func(c *board.Card) error { c.State, c.Question = board.Waiting, "哪个分支？"; return nil }); err != nil {
		t.Fatal(err)
	}
	if about := a.chatTaskContext(turn); !strings.Contains(about, c.ID) || !strings.Contains(about, "哪个分支") {
		t.Fatal(about)
	}
	if ok, text, err := call(chatBotOwner+"code", chatAnswerTool, answer); !ok {
		t.Fatal(text, err)
	}
	if got, _ := a.Board.Get(c.ID); len(got.Answers) != 1 || got.Answers[0].Text != "main" {
		t.Fatalf("%+v", got)
	}
}

func TestChatWorkspaceIsNamedExactly(t *testing.T) {
	a := chatApp(t)
	w, err := a.Workspaces.Create("登录页", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{w.ID, "登录页"} {
		if id, err := a.chatWorkspace(name); err != nil || id != w.ID {
			t.Fatal(name, id, err)
		}
	}
	if _, err = a.chatWorkspace("登录"); err == nil || !strings.Contains(err.Error(), w.ID) {
		t.Fatal("a guess was taken, or the choices were not told:", err)
	}
}

// The approval and the call it is about come by different ways. Whichever is
// first, the owner reads the whole task, not the runtime's short version.
func TestChatTaskApprovalWaitsForTheCall(t *testing.T) {
	a := chatApp(t)
	view := events.NewSession("s")
	a.sessions.mu.Lock()
	a.sessions.byID = map[string]*pluginSession{"\x00s": {id: "s", runtime: "rt", view: view}}
	a.sessions.mu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		a.sessions.mu.Lock()
		defer a.sessions.mu.Unlock()
		view.Entries = append(view.Entries, &events.Entry{Kind: events.Tool, CallID: "c1", Args: `{"title":"修登录页","body":"很长的说明","workspace":"应用"}`})
	}()
	p, ok := a.chatTaskApproval(t.Context(), "rt", &alrt.ApprovalRequest{SessionID: "s", CallID: "c1", ToolName: chatTaskTool, Reason: "cut…"})
	if !ok || !p.Approval || !strings.Contains(p.Title, "修登录页") || !strings.Contains(p.Text, "很长的说明") || !strings.Contains(p.Text, "应用") {
		t.Fatalf("%v %+v", ok, p)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, ok = a.chatTaskApproval(ctx, "rt", &alrt.ApprovalRequest{SessionID: "s", CallID: "unknown", ToolName: chatTaskTool}); ok {
		t.Fatal("asked to approve what nobody can read")
	}
}
