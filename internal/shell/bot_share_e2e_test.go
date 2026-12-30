package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// TestBotExportAndImportE2E verifies the full desktop UI round-trip for
// sharing a bot:
//  1. A self-made bot shows 分享 / 导出并分享… in its settings rail, while a
//     first-party bot (Loom) does not.
//  2. Exporting writes a valid .alcovebot archive (without memory/ or home)
//     and offers 在文件夹中显示.
//  3. Importing the exported .alcovebot from the sidebar stages it, opens the
//     confirmation page, and 加为联系人 adds it as a local imported contact.
//  4. Declining an imported bot removes it from pending imports without adding
//     a contact.
func TestBotExportAndImportE2E(t *testing.T) {
	// ---- Device A: create a self-made bot and export it ----
	sA, ttA := newShell(t)
	offSettings(sA)
	ttA.SetSize(1280, 900)

	def := bots.Def{
		ID:        "weekly",
		Name:      "周报助手",
		Signature: "每周五把这一周做的事整理成一页",
		Source:    bots.SourceSelf,
		Home:      sA.App.Identity.ID,
		Triggers:  []bots.Trigger{{Kind: "chat"}},
		Permissions: bots.Permissions{
			Network: []string{"*"},
		},
	}
	b, err := sA.App.PutBot(def, "# 周报助手\n\n帮你整理每周进展。\n")
	if err != nil {
		t.Fatalf("PutBot: %v", err)
	}
	exDir := filepath.Join(b.Dir, "examples")
	if err := os.MkdirAll(exDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "hello.md"), []byte("---\ntrigger: chat\ninput: 你好\nexpect: 周报\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Put a private memory file that must NOT travel in the exported package.
	memDir := filepath.Join(b.Dir, "memory")
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "secret.md"), []byte("private-note-xyz"), 0o600); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	var savedName, savedPath, revealedPath string
	sA.SaveBotFile = func(name string) (string, error) {
		savedName = name
		savedPath = filepath.Join(outDir, name)
		return savedPath, nil
	}
	sA.Reveal = func(path string) { revealedPath = path }

	sA.mu.Lock()
	sA.loadContacts()
	sA.mu.Unlock()
	until(t, ttA, sA, func() bool {
		if sA.bots.loading {
			return false
		}
		for _, ct := range sA.bots.contacts {
			if ct.ID == "weekly" {
				return true
			}
		}
		return false
	})
	ttA.Frame()

	// First-party bot (Loom) must not offer export.
	if err := ttA.Click("Loom"); err != nil {
		t.Fatalf("click Loom: %v", err)
	}
	until(t, ttA, sA, func() bool { return !sA.bots.loading })
	ttA.Frame()
	boardClick(t, ttA, "设定")
	if ttA.HasText("导出并分享…") {
		t.Fatalf("first-party bot Loom must not show export button")
	}

	// Self-made bot shows 导出并分享… and writes the .alcovebot archive.
	if err := ttA.Click("周报助手"); err != nil {
		t.Fatalf("click 周报助手: %v", err)
	}
	until(t, ttA, sA, func() bool { return !sA.bots.loading })
	ttA.Frame()
	boardClick(t, ttA, "设定")
	if !ttA.HasText("导出并分享…") {
		t.Fatalf("self-made bot missing export button; texts: %v", ttA.Texts())
	}
	if err := ttA.Click("导出并分享…"); err != nil {
		t.Fatalf("click 导出并分享…: %v", err)
	}
	until(t, ttA, sA, func() bool {
		st := sA.bots.exports[sA.App.Identity.ID+"/weekly"]
		return st != nil && !st.busy && st.path != ""
	})
	ttA.Frame()

	if savedName != "周报助手.alcovebot" {
		t.Fatalf("suggested file name = %q, want 周报助手.alcovebot", savedName)
	}
	raw, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	pkg, err := bots.ReadPackage(raw)
	if err != nil {
		t.Fatalf("ReadPackage: %v", err)
	}
	if pkg.Def.ID != "weekly" || pkg.Def.Home != "" {
		t.Fatalf("exported def = %+v, want id=weekly and empty home", pkg.Def)
	}
	for name := range pkg.Files {
		if strings.HasPrefix(name, "memory/") || strings.HasPrefix(name, "home/") {
			t.Fatalf("exported package leaked %s", name)
		}
	}
	if !ttA.HasText("已导出：周报助手.alcovebot") {
		t.Fatalf("export status not shown; texts: %v", ttA.Texts())
	}
	if err := ttA.Click("在文件夹中显示"); err != nil {
		t.Fatalf("click 在文件夹中显示: %v", err)
	}
	until(t, ttA, sA, func() bool { return revealedPath == savedPath })

	// ---- Device B: import the exported .alcovebot, confirm, then decline another ----
	sB, ttB := newShell(t)
	offSettings(sB)
	ttB.SetSize(1280, 900)
	sB.PickBotFile = func() (string, error) { return savedPath, nil }

	sB.mu.Lock()
	sB.loadContacts()
	sB.mu.Unlock()
	until(t, ttB, sB, func() bool { return len(sB.bots.contacts) > 0 && !sB.bots.loading })
	ttB.Frame()

	if err := ttB.Click("添加 Bot"); err != nil {
		t.Fatalf("click 添加 Bot: %v", err)
	}
	ttB.Frame()
	if err := ttB.Click("从 .alcovebot 文件导入 Bot"); err != nil {
		t.Fatalf("choose 导入 Bot: %v", err)
	}
	until(t, ttB, sB, func() bool {
		return sB.page == pageBotImport && len(sB.bots.imports) == 1 && !sB.bots.importing
	})
	ttB.Frame()

	if !sB.bots.imports[0].Check.OK {
		t.Fatalf("staged import check not OK: %v", sB.bots.imports[0].Check.Errors)
	}
	if !ttB.HasText("周报助手") || !ttB.HasText("来自 周报助手.alcovebot · 加为联系人？") {
		t.Fatalf("import confirmation page missing bot info; texts: %v", ttB.Texts())
	}
	if err := ttB.Click("加为联系人"); err != nil {
		t.Fatalf("click 加为联系人: %v", err)
	}
	until(t, ttB, sB, func() bool {
		if sB.bots.confirming != "" || sB.bots.loading {
			return false
		}
		for _, ct := range sB.bots.contacts {
			if ct.ID == "weekly" {
				return true
			}
		}
		return false
	})
	ttB.Frame()

	got, err := sB.App.Bots.Get("weekly")
	if err != nil {
		t.Fatalf("imported bot missing in store: %v", err)
	}
	if got.Source != bots.SourceImported || got.Home != sB.App.Identity.ID {
		t.Fatalf("imported bot source=%q home=%q, want imported / %q", got.Source, got.Home, sB.App.Identity.ID)
	}
	if len(got.Permissions.Network) != 0 {
		t.Fatalf("unticked network:* should not be granted on import, got %v", got.Permissions.Network)
	}
	if sB.page != botPage(sB.App.Identity.ID, "weekly") {
		t.Fatalf("after confirm, page = %q, want %q", sB.page, botPage(sB.App.Identity.ID, "weekly"))
	}

	// ---- Device C: import and decline ----
	sC, ttC := newShell(t)
	offSettings(sC)
	ttC.SetSize(1280, 900)
	sC.PickBotFile = func() (string, error) { return savedPath, nil }

	sC.mu.Lock()
	sC.loadContacts()
	sC.mu.Unlock()
	until(t, ttC, sC, func() bool { return len(sC.bots.contacts) > 0 && !sC.bots.loading })
	ttC.Frame()

	if err := ttC.Click("添加 Bot"); err != nil {
		t.Fatalf("click 添加 Bot on C: %v", err)
	}
	ttC.Frame()
	if err := ttC.Click("从 .alcovebot 文件导入 Bot"); err != nil {
		t.Fatalf("choose 导入 Bot on C: %v", err)
	}
	until(t, ttC, sC, func() bool { return sC.page == pageBotImport && len(sC.bots.imports) == 1 })
	ttC.Frame()

	if err := ttC.Click("不要了"); err != nil {
		t.Fatalf("click 不要了: %v", err)
	}
	until(t, ttC, sC, func() bool { return sC.bots.confirming == "" && len(sC.bots.imports) == 0 && !sC.bots.loading })
	if _, err := sC.App.Bots.Get("weekly"); err == nil {
		t.Fatalf("declined bot must not be installed")
	}
}
