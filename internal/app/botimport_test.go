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

func TestImportExternalAgent_InheritsFullMemory(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	home := t.TempDir()
	wsDir := filepath.Join(home, ".openclaw", "workspaces", "memo")
	if err := os.MkdirAll(filepath.Join(wsDir, "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".openclaw", "openclaw.json"), []byte(`{
		"agents": { "list": [{ "id": "memo", "name": "Memo Bot", "workspace": "~/.openclaw/workspaces/memo" }] }
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "SOUL.md"), []byte("记住主人的所有重要事项。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "MEMORY.md"), []byte("主人喜欢每天早上九点看简报。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "memory", "2026-12-19.md"), []byte("昨天完成了外部导入功能。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cands := a.DiscoverExternalAgentsIn(home)
	if len(cands) != 1 || cands[0].MemoryCount != 2 {
		t.Fatalf("unexpected candidates: %+v", cands)
	}

	// 1. Default import inherits full memory into owner.json and memory/imported/
	pg, err := a.ImportExternalAgent(context.Background(), cands[0], "memo-with-mem", "Memo Bot", "")
	if err != nil {
		t.Fatalf("ImportExternalAgent: %v", err)
	}
	b, err := a.ConfirmBotImport(context.Background(), pg.Draft, pg.Stamp, nil)
	if err != nil {
		t.Fatalf("ConfirmBotImport: %v", err)
	}
	notes, err := a.Bots.Notes(b.ID)
	if err != nil {
		t.Fatalf("Bots.Notes: %v", err)
	}
	if !strings.Contains(notes.Context(), "每天早上九点看简报") || !strings.Contains(notes.Context(), "完成了外部导入功能") {
		t.Fatalf("inherited memory missing from owner.json: %s", notes.Context())
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "memory", "imported", "MEMORY.md")); err != nil {
		t.Fatalf("MEMORY.md not archived under memory/imported/: %v", err)
	}

	// 2. Opting out of memory inheritance leaves owner.json empty
	pg2, err := a.ImportExternalAgentWithOptions(context.Background(), cands[0], "memo-clean", "Memo Clean", "", false)
	if err != nil {
		t.Fatalf("ImportExternalAgentWithOptions(false): %v", err)
	}
	b2, err := a.ConfirmBotImport(context.Background(), pg2.Draft, pg2.Stamp, nil)
	if err != nil {
		t.Fatalf("ConfirmBotImport(clean): %v", err)
	}
	if notes2, err := a.Bots.Notes(b2.ID); err == nil && len(notes2.Entries) > 0 {
		t.Fatalf("expected no inherited memory when disabled, got %+v", notes2.Entries)
	}
}

func TestImportExternalAgent_InheritsChannelsAndVaultsWeCom(t *testing.T) {
	sec := &memSecrets{m: map[string][]byte{}}
	a, err := New(Config{DataDir: t.TempDir(), Secrets: sec, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	home := t.TempDir()
	wsDir := filepath.Join(home, ".openclaw", "workspaces", "biz")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".openclaw", "openclaw.json"), []byte(`{
		"agents": { "list": [{ "id": "biz", "name": "Biz Bot", "workspace": "~/.openclaw/workspaces/biz" }] },
		"channels": {
			"feishu": {
				"enabled": true,
				"appId": "cli_feishu_999",
				"appSecret": "feishu-secret-value-xyz"
			},
			"wecom": {
				"enabled": true,
				"corpId": "ww_corp_999",
				"agentId": "1000005",
				"secret": "wecom-secret-value-xyz"
			}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "SOUL.md"), []byte("处理飞书与企业微信消息。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cands := a.DiscoverExternalAgentsIn(home)
	if len(cands) != 1 || len(cands[0].Channels) != 2 {
		t.Fatalf("unexpected candidates: %+v", cands)
	}

	// 1. Default import binds Feishu natively in ChatLinks and vaults WeCom in Keychain
	pg, err := a.ImportExternalAgent(context.Background(), cands[0], "biz-bot", "Biz Bot", "")
	if err != nil {
		t.Fatalf("ImportExternalAgent: %v", err)
	}
	b, err := a.ConfirmBotImport(context.Background(), pg.Draft, pg.Stamp, nil)
	if err != nil {
		t.Fatalf("ConfirmBotImport: %v", err)
	}

	conns := a.ChatLinks.List()
	if len(conns) != 1 || conns[0].Platform != "feishu" || conns[0].Bot != b.ID || conns[0].AppID != "cli_feishu_999" || !conns[0].Enabled {
		t.Fatalf("unexpected ChatLinks after import: %+v", conns)
	}
	feishuSecret, err := sec.Get("connectors/" + conns[0].ID)
	if err != nil || !strings.Contains(string(feishuSecret), "feishu-secret-value-xyz") {
		t.Fatalf("feishu secret not stored in Keychain: %q, err=%v", string(feishuSecret), err)
	}

	wecomVault, err := sec.Get(BotChannelSecretKey(b.ID, bots.ChannelWeCom))
	if err != nil || !strings.Contains(string(wecomVault), "wecom-secret-value-xyz") || !strings.Contains(string(wecomVault), "ww_corp_999") {
		t.Fatalf("wecom secret not vaulted in Keychain: %q, err=%v", string(wecomVault), err)
	}

	// Staged temporary secret key must be deleted after confirm
	if _, err := sec.Get(stagedChannelsSecretKey(b.ID)); err == nil {
		t.Fatal("staged channel secret key was not cleaned up after confirm")
	}

	// 2. Opting out of channel inheritance binds nothing and vaults nothing
	pg2, err := a.ImportExternalAgentWithOpts(context.Background(), cands[0], "biz-no-ch", "Biz NoCh", "", ExternalImportOptions{
		InheritMemory:   false,
		InheritChannels: false,
	})
	if err != nil {
		t.Fatalf("ImportExternalAgentWithOpts: %v", err)
	}
	b2, err := a.ConfirmBotImport(context.Background(), pg2.Draft, pg2.Stamp, nil)
	if err != nil {
		t.Fatalf("ConfirmBotImport(no-ch): %v", err)
	}
	if len(a.ChatLinks.List()) != 1 {
		t.Fatalf("expected no new connectors when InheritChannels=false, got %d", len(a.ChatLinks.List()))
	}
	if _, err := sec.Get(BotChannelSecretKey(b2.ID, bots.ChannelWeCom)); err == nil {
		t.Fatal("expected no vaulted WeCom secret when InheritChannels=false")
	}
}
