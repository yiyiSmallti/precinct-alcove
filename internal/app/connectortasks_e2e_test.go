//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// chatDataDir is an App's data directory. The App's background writes may
// outlive Close by a moment (the ledger of children), which a TempDir's
// strict cleanup would fail the test over.
func chatDataDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "chat-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// The real Index runs the turns of a bot's external chat. Ways this can fail:
//  1. a tool is offered under a name Index does not know, so it is dropped;
//  2. the bot cannot read its own folder, or writes without being allowed;
//  3. another bot's memory can be read, by the tool or by an allowed command;
//  4. a member gets the owner's tools;
//  5. work for the brain goes out without the owner having read all of it, or
//     its question and result never come back.
func TestConnectorChatHasTheBotsTools(t *testing.T) {
	cfg := Config{DataDir: chatDataDir(t), MeshListenAddr: "-", Secrets: &credentials.MemorySecrets{}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.Node == "" || cfg.IndexBin == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()

	// Each message names the one call the model makes; its result is the answer.
	var mu sync.Mutex
	next := map[string]fakemodel.ToolCall{}
	var offered []string
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		var req struct {
			Tools    []struct{ Name string }
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		offered = nil
		for _, tool := range req.Tools {
			offered = append(offered, tool.Name)
		}
		// What follows the latest message of the person.
		said, result := "", ""
		for _, m := range req.Messages {
			var blocks []struct {
				Type, Text string
				Content    json.RawMessage
			}
			_ = json.Unmarshal(m.Content, &blocks)
			for _, b := range blocks {
				if b.Type == "tool_result" {
					result = string(b.Content)
				} else if key := regexp.MustCompile(`#\w+`).FindString(b.Text); key != "" && !strings.Contains(b.Text, "system-reminder") {
					said, result = key, ""
				}
			}
		}
		call, ok := next[said]
		if !ok || result != "" {
			return nil, "结果：" + result
		}
		return &call, ""
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("test", "deepseek-official", model.URL, "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "brain")
	if goruntime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./e2e/fakeplugin")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err = a.Sidecars.Start(ctx, sidecar.Spec{Name: "@precinct/alcove-e2e", Version: "1.0.0", Exe: bin, Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	if !a.Sidecars.HasBotsBrain() {
		t.Fatal("the fake brain did not start")
	}
	bot, err := a.PutBot(bots.Def{ID: "writer", Name: "写手", Source: bots.SourceSelf, Tools: []string{"write", "edit", "bash", "memory_*"}}, "你是写手")
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.PutBot(bots.Def{ID: "diary", Name: "日记", Source: bots.SourceSelf}, "你是日记")
	if err != nil {
		t.Fatal(err)
	}
	own, secret := filepath.Join(bot.Dir, "memory", "own.md"), filepath.Join(other.Dir, "memory", "private.md")
	for path, text := range map[string]string{own: "主人喜欢短句", secret: "只有日记知道的事"} {
		if err = os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	replies := make(chan string, 16)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		replies <- body.Text
	}))
	defer hook.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	k := connectors.Keys{Token: "test-only-webhook-key", Aux: hook.URL}
	link, err := a.ChatLinks.Save(connectors.Config{Platform: connectors.Webhook, Enabled: true, Bot: "writer", Owner: "me", Allow: []string{"friend"}, Port: ln.Addr().(*net.TCPAddr).Port}, k)
	if err != nil {
		t.Fatal(err)
	}
	for !a.ChatLinks.Status(link.ID).Connected && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	n := 0
	say := func(who, text string) {
		t.Helper()
		n++
		payload, _ := json.Marshal(map[string]string{"sender": who, "chat": "room", "thread": "topic", "id": string(rune('a' + n)), "text": text})
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/chat", strings.NewReader(string(payload)))
		req.Header.Set("Authorization", "Bearer "+k.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 202 {
			t.Fatal(res.Status)
		}
	}
	hear := func() string {
		t.Helper()
		select {
		case text := <-replies:
			return text
		case <-ctx.Done():
			t.Fatal(ctx.Err(), a.ChatLinks.Status(link.ID))
			return ""
		}
	}
	allow := func(card string) {
		t.Helper()
		verdict := regexp.MustCompile("允许 [0-9a-f]{4}").FindString(card)
		if verdict == "" {
			t.Fatalf("nothing to approve in %q", card)
		}
		say("me", verdict)
	}
	do := func(key, tool string, input map[string]any) {
		mu.Lock()
		next[key] = fakemodel.ToolCall{Name: tool, Input: input}
		mu.Unlock()
	}

	do("#own", "read", map[string]any{"file_path": "memory/own.md"})
	say("me", "#own")
	if got := hear(); !strings.Contains(got, "主人喜欢短句") {
		t.Fatal("the bot cannot read its own folder:", got)
	}
	mu.Lock()
	got := slices.Clone(offered)
	mu.Unlock()
	want, _ := chatTools(bot.Tools, goruntime.GOOS)
	for _, name := range append(want, chatTaskTool, chatAnswerTool) {
		if !slices.Contains(got, name) {
			t.Errorf("Index does not offer %s: %v", name, got)
		}
	}

	do("#secret", "read", map[string]any{"file_path": secret})
	say("me", "#secret")
	if got := hear(); strings.Contains(got, "只有日记知道的事") || !strings.Contains(got, "别的 bot 的记忆") {
		t.Fatal("another bot's memory was read:", got)
	}
	do("#grep", "grep", map[string]any{"pattern": "日记知道", "path": a.Layout.Root})
	say("me", "#grep")
	if got := hear(); strings.Contains(got, "只有日记知道的事") {
		t.Fatal("another bot's memory was searched:", got)
	}
	if goruntime.GOOS == "darwin" {
		do("#cat", "bash", map[string]any{"command": "cat '" + secret + "'"})
		say("me", "#cat")
		allow(hear())
		if got := hear(); strings.Contains(got, "只有日记知道的事") {
			t.Fatal("an allowed command read another bot's memory:", got)
		}
	}

	note := filepath.Join(bot.Dir, "note.md")
	do("#write", "write", map[string]any{"file_path": "note.md", "content": "记下了"})
	say("me", "#write")
	card := hear()
	if _, err := os.Stat(note); err == nil || !strings.Contains(card, "note.md") {
		t.Fatal("written before it was allowed:", card)
	}
	allow(card)
	hear()
	if raw, err := os.ReadFile(note); err != nil || string(raw) != "记下了" {
		t.Fatal(string(raw), err)
	}

	say("friend", "你好")
	hear()
	mu.Lock()
	got = slices.Clone(offered)
	mu.Unlock()
	if !slices.Equal(got, []string{"ask_user_question"}) {
		t.Fatal("a member's tools:", got)
	}

	body := strings.Repeat("背景说明。", 100) + "最后一句也要看到"
	do("#task", chatTaskTool, map[string]any{"title": "整理周报", "body": body})
	say("me", "#task")
	card = hear()
	if cards, _ := a.Board.List(); len(cards) != 0 || !strings.Contains(card, "整理周报") || !strings.Contains(card, "最后一句也要看到") {
		t.Fatal("handed on before the owner read all of it:", card)
	}
	allow(card)
	if got := hear(); !strings.Contains(got, "已交给本体") {
		t.Fatal(got)
	}
	cards, _ := a.Board.List()
	if len(cards) != 1 || cards[0].Assignee != "writer" || cards[0].Body != body || cards[0].State != board.Queued {
		t.Fatalf("%+v", cards)
	}
	id := cards[0].ID
	question := "写给谁看？"
	if _, err = a.cardsUpdate(ctx, sidecar.CardUpdate{ID: id, State: board.Waiting, Question: &question}); err != nil {
		t.Fatal(err)
	}
	if got := hear(); !strings.Contains(got, question) {
		t.Fatal(got)
	}
	do("#answer", chatAnswerTool, map[string]any{"id": id, "text": "给组长"})
	say("me", "#answer 给组长")
	card = hear()
	if !strings.Contains(card, "给组长") {
		t.Fatal(card)
	}
	allow(card)
	hear()
	if c, _ := a.Board.Get(id); len(c.Answers) != 1 || c.Answers[0].Text != "给组长" {
		t.Fatalf("%+v", c)
	}
	if _, err = a.cardsUpdate(ctx, sidecar.CardUpdate{ID: id, State: board.Done, Deliverable: json.RawMessage(`{"kind":"answer","text":"周报写好了"}`)}); err != nil {
		t.Fatal(err)
	}
	if got := hear(); !strings.Contains(got, "完成了") || !strings.Contains(got, "周报写好了") {
		t.Fatal(got)
	}
}
