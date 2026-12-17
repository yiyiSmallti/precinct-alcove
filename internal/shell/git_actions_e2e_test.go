//go:build e2e

package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A real Index session must see the staged patch and action-specific model,
// and return its answer to the window in the original checkout.
func TestGitActionIndexEndToEnd(t *testing.T) {
	cfg := app.Config{Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES"), MeshListenAddr: "-", AlcoveVersion: "0.1.0", Secrets: &memSecrets{m: map[string][]byte{}}}
	if cfg.Node == "" || cfg.IndexBin == "" || cfg.RuntimeModules == "" {
		t.Skip("Index e2e environment required")
	}
	dir, git := gitTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("staged-change\nAPI_KEY=private-sample\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "f")
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	request := make(chan string, 1)
	model.Respond = func(b []byte) (*fakemodel.ToolCall, string) {
		select {
		case request <- string(b):
		default:
		}
		return nil, "更新测试文件"
	}
	cfg.DataDir = t.TempDir()
	cfg.ScratchDir = t.TempDir()
	s := New(nil)
	cfg.Answerer = s
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.ClosePreviewServer)
	t.Cleanup(s.saves.pending.Wait)
	t.Cleanup(s.inboxSaves.Wait)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("本地测试", "deepseek-official", model.URL, "synthetic-key", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.SetModels(cred.ID, []string{"deepseek-v4-flash", "deepseek-v4-pro"}); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveGitRecipe("commitMessage", app.GitRecipe{Runtime: "index", Credential: cred.ID, Model: "deepseek-v4-pro", Prompt: "recipe-test {basePrompt}"}); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("Git 测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)
	until(t, tt, s, func() bool { return s.find(ws.ID) != nil })
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	s.openGitReview(v, nil, "commitMessage")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.gitReview.busy })
	if err := tt.Click("启动 AI 动作"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !s.gitReview.busy })
	if s.gitReview.preview == nil || strings.Contains(s.gitReview.preview.prompt, "private-sample") {
		t.Fatal("missing or unredacted preview", s.gitReview.err)
	}
	select {
	case <-request:
		t.Fatal("sent before preview confirmation")
	default:
	}
	if err := tt.Click("确认发送"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		if s.gitReview != nil {
			return s.gitReview.err != ""
		}
		tk := v.tasks[v.current]
		return tk != nil && !tk.starting && !tk.session.Running() && (tk.err != "" || len(tk.session.Entries) >= 2)
	})
	if s.gitReview != nil {
		t.Fatal(s.gitReview.err)
	}
	tk := v.tasks[v.current]
	if tk.err != "" || tk.meta.Permission != permission.ReadOnly || tk.meta.Worktree != nil {
		t.Fatalf("action: %s %v", tk.err, tt.Texts())
	}
	select {
	case raw := <-request:
		var req struct {
			Model string `json:"model"`
		}
		if json.Unmarshal([]byte(raw), &req) != nil || req.Model != "deepseek-v4-pro" || !strings.Contains(raw, "recipe-test") || !strings.Contains(raw, "+staged-change") || strings.Contains(raw, "private-sample") {
			t.Fatalf("wrong model or missing staged prompt: model %q", req.Model)
		}
	default:
		t.Fatalf("no request: %v", tt.Texts())
	}
	got, err := a.Creds.Get(cred.ID)
	if err != nil || got.Model != "deepseek-v4-flash" {
		t.Fatal("action changed default credential")
	}
	for _, e := range tk.session.Entries {
		if e.Kind == events.Assistant && strings.Contains(e.Text, "更新测试文件") {
			return
		}
	}
	t.Fatalf("no result: %v", tt.Texts())
}
