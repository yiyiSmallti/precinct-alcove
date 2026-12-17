//go:build e2e

package shell

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// Real Index, real MCP child and host IPC, local scripted model. Refusing the
// final request must resume Index without contacting any external endpoint.
func TestVaultIndexEndToEnd(t *testing.T) {
	s := New(nil)
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", DataDir: t.TempDir(), ScratchDir: t.TempDir(),
		Secrets: &credentials.MemorySecrets{}, Answerer: s, ConfirmVault: s.ConfirmVault, TaskChanged: s.TaskChanged,
		Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.Node == "" || cfg.IndexBin == "" || cfg.RuntimeModules == "" {
		t.Skip("set ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES")
	}
	const pass = "master-vault-example"
	const secret = "private-password-42"
	const user = "private-user-42"
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	var finished atomic.Bool
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		for _, v := range []string{pass, user, secret} {
			if bytes.Contains(body, []byte(v)) {
				t.Error("private input reached model")
			}
		}
		if !bytes.Contains(body, []byte("查一下订单")) || !bytes.Contains(body, []byte("alcove_vault_request")) {
			return nil, "好"
		}
		if bytes.Contains(body, []byte("未授权本次保险库调用")) {
			finished.Store(true)
			return nil, "已取消查询"
		}
		if bytes.Contains(body, []byte("保险库已就绪：orders")) {
			return &fakemodel.ToolCall{Name: "alcove_vault_get", Input: map[string]any{"name": "orders"}}, ""
		}
		if bytes.Contains(body, []byte("tool_result")) {
			return nil, "录入失败"
		}
		return &fakemodel.ToolCall{Name: "alcove_vault_request", Input: map[string]any{"name": "orders", "auth": "Basic", "url": "https://example.com/orders"}}, ""
	}
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err = a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("测试模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	ws, err := a.Workspaces.Create("订单", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	s.mu.Lock()
	s.newTask(ws.ID)
	v := s.view(ws.ID)
	v.draftRuntime = "index"
	s.mu.Unlock()
	tt := ui.NewTester(s.View, 1100, 800)
	tt.Frame()
	boardClick(t, tt, "消息")
	tt.Type("查一下订单")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	wait := func(label string) {
		t.Helper()
		for end := time.Now().Add(12 * time.Second); time.Now().Before(end); {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if tt.HasText(label) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("waiting for %s: %v", label, tt.Texts())
	}
	fill := func(label, value string) {
		boardClick(t, tt, label+"输入框")
		tt.Type(value)
		tt.Frame()
	}
	wait("创建保险库")
	fill("主密码", pass)
	fill("确认主密码", pass)
	boardClick(t, tt, "创建保险库")
	wait("保存并继续")
	if slices.Contains(tt.Texts(), "消息") || slices.Contains(tt.Texts(), "凭证名称") || tt.HasText("密钥输入框") {
		t.Fatal("unexpected fields", tt.Texts())
	}
	fill("用户名", user)
	fill("密码", secret)
	timelineShot(t, tt, "vault-auto")
	boardClick(t, tt, "保存并继续")
	wait("允许一次")
	boardClick(t, tt, "拒绝")
	wait("已取消查询")
	if !finished.Load() {
		t.Fatal("missing denial")
	}
	rows, err := a.Vault.List(ws.ID)
	if err != nil || len(rows) != 1 || rows[0].User != user {
		t.Fatal("vault entry missing")
	}
	s.saves.pending.Wait()
	if err = filepath.WalkDir(cfg.DataDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		for _, v := range []string{pass, user, secret} {
			if bytes.Contains(b, []byte(v)) {
				t.Errorf("private input persisted to %s", filepath.Base(path))
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
