//go:build e2e

package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// Use a real local Index to check the history in the next model request,
// including what a still-running process remembers after a rewind.
func TestChatBranchIndex(t *testing.T) {
	root := t.TempDir()
	cfg := app.Config{DataDir: filepath.Join(root, "data"), ScratchDir: filepath.Join(root, "scratch"), AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.Node == "" || cfg.IndexBin == "" || cfg.RuntimeModules == "" {
		t.Skip("requires local Index runtime")
	}
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	calls := make(chan string, 10)
	model.Respond = func(raw []byte) (*fakemodel.ToolCall, string) { calls <- string(raw); return nil, "完成-echo" }
	s := New(nil)
	cfg.Answerer = s
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	defer a.Close()
	defer s.saves.pending.Wait()
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("本地测试", "deepseek-official", model.URL, "sk-local", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("测试", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1200, 960)
	s.mu.Lock()
	s.newTask(ws.ID)
	v := s.view(ws.ID)
	s.mu.Unlock()
	tt.Frame()
	wait := func(cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(25 * time.Second); ; {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %v", tt.Texts())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	send := func(text string) {
		t.Helper()
		if err := tt.Click("消息"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	answer := func(want string, n int) string {
		t.Helper()
		wait(func() bool {
			tk := v.tasks[v.current]
			return tk != nil && tk.branch == nil && s.chatReady(v, tk) && len(tk.session.Entries) == n && len(calls) > 0
		})
		raw := <-calls
		if !strings.Contains(raw, want) {
			t.Fatalf("model did not receive %s", want)
		}
		return raw
	}
	send("original-token")
	answer("original-token", 2)
	main := v.current
	send("/btw side-token")
	body := answer("side-token", 4)
	if v.current == main || !strings.Contains(body, "original-token") || strings.Contains(body, "/btw") {
		t.Fatal("side question not isolated")
	}
	s.mu.Lock()
	s.openTask(v, main)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("编辑并重发"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	wait(func() bool { b := v.tasks[main].branch; return b != nil && b.plan != nil })
	s.mu.Lock()
	b := v.tasks[main].branch
	b.text = "replacement-token"
	captured := b.available
	s.mu.Unlock()
	if !captured {
		t.Fatal("missing pre-prompt snapshot")
	}
	tt.Frame()
	if err := tt.Click("确认并重发"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	body = answer("replacement-token", 2)
	if strings.Contains(body, "original-token") || strings.Contains(body, "side-token") {
		t.Fatal("discarded context reached the model")
	}
}
