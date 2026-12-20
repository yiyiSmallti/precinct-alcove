package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

func TestBotImportDialog_FromFolderAndConfirm(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)

	// Prepare a Hermes config folder to pick.
	hermesDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(hermesDir, "config.yaml"), []byte(`
model:
  default: claude-3-5-sonnet
  provider: openrouter
agent:
  name: Hermes Concise
  toolsets:
    - web
    - memory
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermesDir, "SOUL.md"), []byte("回答简洁直接，不废话。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s.PickFolder = func() (string, error) { return hermesDir, nil }

	s.mu.Lock()
	s.openBotImport()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.botImport.scanning })
	tt.Frame()

	if !tt.HasText("导入外部 Agent 配置") {
		t.Fatalf("import dialog did not open; texts: %v", tt.Texts())
	}

	if err := tt.Click("选择文件夹…"); err != nil {
		t.Fatalf("click 选择文件夹…: %v", err)
	}
	until(t, tt, s, func() bool { return !s.botImport.busy && len(s.botImport.candidates) == 1 })
	tt.Frame()

	if !tt.HasText("Hermes Concise") {
		t.Fatalf("parsed Hermes candidate not shown; texts: %v", tt.Texts())
	}

	if err := tt.Click("下一步：检查权限"); err != nil {
		t.Fatalf("click 下一步：检查权限: %v", err)
	}
	until(t, tt, s, func() bool { return !s.botImport.busy && s.botImport.confirmPage != nil })
	tt.Frame()

	if !tt.HasText("加为联系人？") {
		t.Fatalf("confirm step not shown; texts: %v", tt.Texts())
	}

	if err := tt.Click("加为联系人"); err != nil {
		t.Fatalf("click 加为联系人: %v", err)
	}
	until(t, tt, s, func() bool { return !s.botImport.open })
	tt.Frame()

	b, err := s.App.Bots.Get("hermes-concise")
	if err != nil {
		t.Fatalf("imported bot not found in store: %v", err)
	}
	if b.Source != bots.SourceImported || b.SoulName != "Hermes Concise" {
		t.Fatalf("unexpected bot: %+v", b)
	}
}
