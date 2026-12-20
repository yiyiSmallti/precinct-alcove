package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestImportExternalAgent_EndToEnd(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	home := t.TempDir()
	wsDir := filepath.Join(home, ".openclaw", "workspaces", "analyst")
	if err := os.MkdirAll(filepath.Join(wsDir, "skills", "sql-check"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".openclaw", "openclaw.json"), []byte(`{
		"agents": {
			"list": [{
				"id": "analyst",
				"name": "Data Analyst",
				"description": "负责指标分析与异常排查",
				"workspace": "~/.openclaw/workspaces/analyst"
			}]
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "SOUL.md"), []byte("你是一名严谨的数据分析师。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "skills", "sql-check", "SKILL.md"), []byte("---\nname: sql-check\ndescription: 检查 SQL\n---\n先确认时间范围。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cands := a.DiscoverExternalAgentsIn(home)
	if len(cands) != 1 {
		t.Fatalf("discovered %d candidates, want 1", len(cands))
	}

	pg, err := a.ImportExternalAgent(context.Background(), cands[0], "my-analyst", "数据分析师", "负责指标排查")
	if err != nil {
		t.Fatalf("ImportExternalAgent: %v", err)
	}
	if !pg.Check.OK {
		t.Fatalf("Check not OK: errors=%v", pg.Check.Errors)
	}
	if pg.ID != "my-analyst" || pg.Name != "数据分析师" {
		t.Fatalf("unexpected page: %+v", pg)
	}

	b, err := a.ConfirmBotImport(context.Background(), pg.Draft, pg.Stamp, nil)
	if err != nil {
		t.Fatalf("ConfirmBotImport: %v", err)
	}
	if b.ID != "my-analyst" || b.Source != bots.SourceImported || b.SoulName != "数据分析师" {
		t.Fatalf("unexpected installed bot: %+v", b)
	}
	if !strings.Contains(b.Soul, "严谨的数据分析师") {
		t.Fatalf("bot soul missing imported content: %q", b.Soul)
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "skills", "sql-check", "SKILL.md")); err != nil {
		t.Fatalf("imported skill not copied into bot dir: %v", err)
	}

	// Re-discovering should now suggest a non-colliding ID if analyst were taken.
	cands2, err := a.InspectExternalAgentText("name: Data Analyst\nsoul: hi\n", "my-analyst")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands2) != 1 || cands2[0].SuggestedID == "my-analyst" {
		t.Fatalf("expected deduplicated ID, got %+v", cands2)
	}
}

func TestImportExternalAgent_RespectsOrgPolicyDeny(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	if err := a.Sidecars.Settings.Write(sidecar.PolicyNS, []byte(`{"alcove_bots":{"import":"deny"}}`)); err != nil {
		t.Fatal(err)
	}

	cands, err := a.InspectExternalAgentText("---\nname: Hermes\n---\n直接回答问题。\n", "hermes")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportExternalAgent(context.Background(), cands[0], "hermes", "Hermes", ""); err == nil || !strings.Contains(err.Error(), "组织策略不允许导入") {
		t.Fatalf("expected org policy deny error, got %v", err)
	}
}
