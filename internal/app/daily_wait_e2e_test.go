//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A Daily worker asks a question that the assigning bot escalates. While
// session.wait is blocked the assignee's next turn must see the wait, and
// after a human answer the very same worker must finish.
func TestDailyEscalatedQuestionIndex(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.IndexBin == "" || cfg.Node == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	observed := make(chan string, 8)
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		s := string(body)
		switch {
		case strings.Contains(s, "派单的主 Bot"):
			observed <- "review"
			return nil, `{"decision":"escalate"}`
		case strings.Contains(s, "询问卡片进度"):
			if strings.Contains(s, "正在等用户回答问题") && strings.Contains(s, "card-demo") {
				observed <- "waiting"
			} else {
				observed <- "clear"
			}
			return nil, "已检查"
		case strings.Contains(s, "tool_result"):
			if strings.Contains(s, "只做离线测试") {
				observed <- "resumed"
			}
			return nil, "完成"
		default:
			return &fakemodel.ToolCall{Name: "ask_user_question", Input: map[string]any{"questions": []any{map[string]string{"id": "testing", "question": "如何测试依赖？"}}}}, ""
		}
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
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
	ws, err := a.Workspaces.Create("测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	brain := func(dir string) *alrt.Process {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		p, err := a.launchWith(ctx, runtimeCmd{kind: alrt.KindIndex, command: cfg.Node, args: []string{cfg.IndexBin, "--home", filepath.Join(dir, ".alcove-index")}}, "daily", dir, nil, nil, "", true, "", "", false)
		if err != nil {
			t.Fatal(err)
		}
		a.sessions.mu.Lock()
		if a.sessions.handles == nil {
			a.sessions.handles = map[runtimeGrant]*alrt.Process{}
		}
		a.sessions.handles[runtimeGrant{dailyBrain, p.ID}] = p
		a.sessions.mu.Unlock()
		return p
	}
	brain(filepath.Join(a.Layout.Root, "bot"))
	bot := brain(filepath.Join(a.Bots.Dir, "code"))
	card, err := a.Board.Put(board.Card{ID: "card-demo", Title: "测试", Assignee: "code", Home: a.Identity.ID, Origin: "index", State: board.Running, WorkspaceID: ws.ID, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := sidecar.TaskRequest{ID: "daily-escalate", Origin: "daily", Title: card.Title, Bot: card.Assignee, ReviewCard: card.ID, Prompt: "执行离线任务"}
	sid := TaskSessionID(dailyBrain, req.ID)
	if _, err = a.startIn(ctx, dailyBrain, req, sid, alrt.KindIndex, permission.Workspace, ws.ID, taskPersonal); err != nil {
		t.Fatal(err)
	}
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-observed:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatal("timeout waiting for", want)
		}
	}
	expect("review")
	var id string
	for id == "" {
		_, qs := a.remote.pending()
		if len(qs) > 0 && qs[0].Request.SessionID == sid {
			id = qs[0].Request.RequestID
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no pending question")
		case <-time.After(10 * time.Millisecond):
		}
	}
	ask := func() {
		t.Helper()
		const session = "orchestrator-test"
		if _, err := a.promptPluginRuntime(ctx, dailyBrain, bot.ID, session, "询问卡片进度", alrt.PromptOptions{Agent: json.RawMessage(`{"systemPrompt":"查询","tools":[]}`)}); err != nil {
			t.Fatal(err)
		}
		if err := bot.Wait(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	expect("waiting")
	if err = a.remote.AnswerQuestion(id, []alrt.Answer{{ID: "testing", Custom: "只做离线测试"}}); err != nil {
		t.Fatal(err)
	}
	expect("resumed")
	ask()
	expect("clear")
}

// Exercise a real Index process against an offline model, from task.start
// through the first tool call. No workspace picker is installed.
func TestDailyFreshBotIndex(t *testing.T) {
	t.Run("bound", func(t *testing.T) { testFreshIndex(t, false) })
	if runtime.GOOS == "darwin" {
		t.Run("isolated", func(t *testing.T) { testFreshIndex(t, true) })
	}
}

func testFreshIndex(t *testing.T, isolated bool) {
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.IndexBin == "" || cfg.Node == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()

	cfg.ScratchDir = t.TempDir()
	script := filepath.Join(cfg.DataDir, "bots", "maker", "scripts", "make.sh")
	previous := filepath.Join(cfg.ScratchDir, "previous.txt")
	mode := "bound"
	if isolated {
		mode = bots.WorkspaceIsolated
	}
	seen := make(chan string, 1)
	render := isolated && os.Getenv("ALCOVE_TEST_TASK_BROWSER") == "1"
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		if render && strings.Count(string(body), "tool_result") == 1 {
			return &fakemodel.ToolCall{Name: "render_html", Input: map[string]any{
				"page": "index.html", "width": 390, "height": 844, "output": "shots/demo.png",
				"steps": []map[string]string{{"action": "click", "value": "button"}, {"action": "wait_for", "value": "dialog[open]"}},
			}}, ""
		}
		if strings.Contains(string(body), "tool_result") {
			return nil, "完成"
		}
		select {
		case seen <- string(body):
		default:
		}
		if isolated {
			cmd := fmt.Sprintf("bash %q %q", script, previous)
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": cmd}}, ""
		}
		return &fakemodel.ToolCall{Name: "write", Input: map[string]any{"file_path": "demo.txt", "content": "isolated"}}, ""
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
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

	b, err := a.Bots.Put(bots.Def{ID: "maker", Name: "测试", Source: bots.SourceSelf, Hands: bots.Hands{Workspaces: mode, Executors: []string{"index"}}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(b.Dir, "scripts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if isolated {
		skill := filepath.Join(b.Dir, "skills", "demo", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(skill, []byte("reusable"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(previous, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(script, []byte(`set -eu
skill="$(dirname "$0")/../skills/demo/SKILL.md"
test "$(cat "$skill")" = reusable
if cat "$1" || ls .. || echo bad >> "$0" || echo bad >> "$skill"; then exit 1; fi
ln -s "$1" alias
if cat alias || cat "$0.previous"; then exit 2; fi
echo '<button onclick="document.querySelector(&quot;dialog&quot;).showModal()">Open</button><dialog>OK</dialog>' > index.html
echo isolated > demo.txt
`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req := sidecar.TaskRequest{ID: "isolated", Bot: b.ID, Origin: "daily", Title: "任务", Prompt: "write file demo.txt", Executor: "index", Worktree: "independent"}
	start, err := a.startTask(ctx, dailyBrain, req)
	if err != nil || !start.Accepted {
		t.Fatalf("start %+v %v", start, err)
	}
	w, err := a.Workspaces.Find(start.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case prompt := <-seen:
		if !strings.Contains(prompt, dir) {
			t.Fatal("missing installed scripts path")
		}
	case <-ctx.Done():
		t.Fatal("no model request")
	}
	waitForOutput := func(project string) {
		t.Helper()
		for {
			if data, err := os.ReadFile(filepath.Join(project, "demo.txt")); err == nil && strings.TrimSpace(string(data)) == "isolated" {
				if !render {
					return
				}
				if f, err := os.Open(filepath.Join(project, "shots/demo.png")); err == nil {
					defer f.Close()
					cfg, err := png.DecodeConfig(f)
					if err != nil || cfg.Width != 390 || cfg.Height != 844 {
						t.Fatalf("screenshot: %+v %v", cfg, err)
					}
					return
				}
			}
			select {
			case <-ctx.Done():
				t.Fatal("no file in the dedicated project", project)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	waitForOutput(w.Dir)
	retry, err := a.startTask(ctx, dailyBrain, req)
	if err != nil || retry.WorkspaceID != start.WorkspaceID || retry.SessionID != start.SessionID {
		t.Fatalf("retry %+v %v", retry, err)
	}
	if !isolated {
		return
	}
	// Even a link placed in the trusted scripts folder cannot lend a
	// subsequent task the original project's output.
	if err := os.Symlink(filepath.Join(w.Dir, "demo.txt"), script+".previous"); err != nil {
		t.Fatal(err)
	}
	req.ID, req.ReuseOf = "another", req.ID
	second, err := a.startTask(ctx, dailyBrain, req)
	if err != nil || !second.Accepted || second.WorkspaceID == start.WorkspaceID {
		t.Fatalf("same title: %+v %v", second, err)
	}
	next, err := a.Workspaces.Find(second.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	waitForOutput(next.Dir)
}

// Exercise the actual Index process against a local model endpoint. Reusing
// the same session after a model change must retain the preceding turns.
func TestDailyIndexInboxModelSwitch(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.IndexBin == "" || cfg.Node == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	requests := make(chan string, 8)
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		requests <- string(body)
		return nil, "上一轮回复"
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	writeInstalled(t, a, map[string]any{dailyBrain: map[string]any{"name": dailyBrain, "targets": []string{"daily"}, "assistant": true, "capabilities": []string{"inbox", "background"}}})
	dir := filepath.Join(a.Layout.Root, "bot")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const flash, pro = "deepseek-v4-flash", "deepseek-v4-pro"
	cred, err := a.Creds.Add("test", "deepseek-official", model.URL, "sk-test", flash)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.SetModels(cred.ID, []string{flash, pro}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	turn := func(text, want string) {
		t.Helper()
		h, err := a.ensureForPlugin(ctx, dailyBrain, "daily", dir, alrt.KindIndex, "", nil, true)
		if err != nil {
			t.Fatal(err)
		}
		p := a.Runtimes.ByID(h.ID)
		const session = "orchestrator-test"
		if _, err := a.promptPluginRuntime(ctx, dailyBrain, h.ID, session, text, alrt.PromptOptions{Agent: json.RawMessage(`{"systemPrompt":"测试","tools":[]}`)}); err != nil {
			t.Fatal(err)
		}
		if err := p.Wait(ctx, session); err != nil {
			t.Fatal(err)
		}
		select {
		case req := <-requests:
			var r struct{ Model string }
			if err := json.Unmarshal([]byte(req), &r); err != nil {
				t.Fatal(err)
			}
			if r.Model != want || !strings.Contains(req, text) || !strings.Contains(req, "第一轮") || (text != "第一轮" && !strings.Contains(req, "上一轮回复")) {
				t.Fatalf("want %s with history, got %.700s", want, req)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	turn("第一轮", flash)
	if err := a.SetBotModel(bots.IndexID, &BotModel{Credential: cred.ID, Model: pro}); err != nil {
		t.Fatal(err)
	}
	turn("第二轮", pro)
	if err := a.SetBotModel(bots.IndexID, nil); err != nil {
		t.Fatal(err)
	}
	turn("第三轮", flash)
}
