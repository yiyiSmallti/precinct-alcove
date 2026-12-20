package bots

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverExternalAgents_OpenClawHermesClaude(t *testing.T) {
	home := t.TempDir()

	// 1. OpenClaw (~/.openclaw) with JSONC comments, trailing comma, 2 agents, skills, .env and memory
	writeTestFile(t, filepath.Join(home, ".openclaw", "openclaw.json"), `{
		// OpenClaw config with comments and trailing commas
		"agents": {
			"defaults": {
				"workspace": "~/.openclaw/workspace",
				"model": {
					"primary": "anthropic/claude-3-7-sonnet",
					"fallback": "openai/gpt-4o",
				},
			},
			"list": [
				{
					"id": "chief",
					"name": "Chief of Staff",
					"description": "整理日程与会议纪要",
					"workspace": "~/.openclaw/workspaces/chief",
					"skills": ["daily-brief"],
				},
				{
					"id": "researcher",
					"identity": { "name": "Deep Scout", "theme": "专注技术调研" },
					"workspace": "~/.openclaw/workspaces/researcher",
					"model": "openai/o3-mini",
				},
			],
		},
	}`)
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "SOUL.md"), "# SOUL\n说话简洁直接，先给结论再给行动项。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "AGENTS.md"), "## Boot\n每次先核对今天的重要待办。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "skills", "daily-brief", "SKILL.md"), "---\nname: daily-brief\ndescription: 生成每日简报\n---\n按优先级列出今日事项。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", ".env"), "OPENAI_API_KEY=sk-secret\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "memory", "2026-12-01.md"), "private memory\n")

	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "researcher", "IDENTITY.md"), "- **Name:** Deep Scout\n- **Vibe:** 冷静、严谨的调研员\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "researcher", "SOUL.md"), "只给有出处的结论，不编造事实。\n")

	// 2. Hermes (~/.hermes + named profile)
	writeTestFile(t, filepath.Join(home, ".hermes", "config.yaml"), `
# Hermes main config
model:
  default: claude-3-5-sonnet
  provider: openrouter
agent:
  max_turns: 40
  toolsets:
    - web
    - browser
    - memory
  personalities:
    sharp: >
      Be sharp, pragmatic, and concise.
      Skip corporate filler.
display:
  personality: sharp
`)
	writeTestFile(t, filepath.Join(home, ".hermes", "SOUL.md"), "你是主人的高效技术顾问。\n")
	writeTestFile(t, filepath.Join(home, ".hermes", ".env"), "OPENROUTER_API_KEY=secret\n")

	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "reviewer", "config.yaml"), `
model:
  default: gpt-4o
  provider: openai
agent:
  toolsets: [terminal, file]
`)
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "reviewer", "SOUL.md"), "---\nname: Code Hawk\n---\n专注找 bug 和安全隐患。\n")

	// 3. Claude Code subagent (~/.claude/agents/sec-auditor.md)
	writeTestFile(t, filepath.Join(home, ".claude", "agents", "sec-auditor.md"), `---
name: Security Auditor
description: 审查代码里的权限边界与注入风险
tools: Read, Grep, WebSearch
model: sonnet
---

你是一名安全审计专家，重点关注认证、越权和命令注入。
`)

	cands := DiscoverExternalAgents(home)
	if len(cands) != 5 {
		t.Fatalf("discovered %d candidates, want 5: %+v", len(cands), cands)
	}

	byID := map[string]ExternalCandidate{}
	for _, c := range cands {
		byID[c.SuggestedID] = c
	}

	// Verify OpenClaw chief
	chief, ok := byID["chief"]
	if !ok {
		t.Fatalf("missing OpenClaw chief candidate; got %v", byID)
	}
	if chief.Kind != ExternalOpenClaw || chief.Name != "Chief of Staff" {
		t.Fatalf("chief mismatch: %+v", chief)
	}
	if chief.ModelHint != "anthropic/claude-3-7-sonnet" {
		t.Fatalf("chief modelHint = %q", chief.ModelHint)
	}
	if !slices.Contains(chief.Skills, "daily-brief") {
		t.Fatalf("chief skills = %v, want daily-brief", chief.Skills)
	}
	for k := range chief.Package.Files {
		if strings.Contains(k, ".env") || strings.HasPrefix(k, "memory/") {
			t.Fatalf("sensitive file leaked into package: %s", k)
		}
	}

	// Verify Hermes root
	hermes, ok := byID["hermes"]
	if !ok {
		t.Fatalf("missing Hermes root candidate; got %v", byID)
	}
	if hermes.Kind != ExternalHermes || hermes.ModelHint != "openrouter/claude-3-5-sonnet" {
		t.Fatalf("hermes mismatch: %+v", hermes)
	}
	if !strings.Contains(string(hermes.Package.Files["SOUL.md"]), "Be sharp, pragmatic, and concise.") {
		t.Fatalf("hermes custom personality not merged into SOUL.md: %s", string(hermes.Package.Files["SOUL.md"]))
	}
	if !slices.Contains(hermes.Tools, "browser_*") || !slices.Contains(hermes.Tools, "web_search") {
		t.Fatalf("hermes tools = %v", hermes.Tools)
	}

	// Verify Hermes profile
	rev, ok := byID["hermes-reviewer"]
	if !ok {
		t.Fatalf("missing Hermes reviewer profile; got %v", byID)
	}
	if rev.Name != "Code Hawk" || !slices.Contains(rev.Tools, "sandbox_*") {
		t.Fatalf("hermes reviewer mismatch: %+v", rev)
	}

	// Verify Claude Code subagent
	sec, ok := byID["security-auditor"]
	if !ok {
		t.Fatalf("missing Claude Code candidate; got %v", byID)
	}
	if sec.Kind != ExternalClaudeCode || !slices.Contains(sec.Tools, "sandbox_*") || !slices.Contains(sec.Tools, "web_search") {
		t.Fatalf("claude candidate mismatch: %+v", sec)
	}

	// Every candidate must finalize, stage and pass Workshop.Check!
	store := &Store{Dir: filepath.Join(t.TempDir(), "bots"), Device: "dev-1"}
	ws := &Workshop{Store: store, Area: ".imports"}
	for _, c := range cands {
		pkg, err := FinalizeCandidate(c, c.SuggestedID, c.Name, c.Signature)
		if err != nil {
			t.Fatalf("FinalizeCandidate(%s): %v", c.SuggestedID, err)
		}
		st, err := ws.Stage(pkg, SourceImported, c.KindLabel, time.Now())
		if err != nil {
			t.Fatalf("Stage(%s): %v", c.SuggestedID, err)
		}
		chk := ws.Check(st.ID, nil, false, nil)
		if !chk.OK {
			t.Fatalf("Check(%s) failed: errors=%v warnings=%v", st.ID, chk.Errors, chk.Warnings)
		}
	}
}

func TestParseExternalText(t *testing.T) {
	// 1. Pasted OpenClaw JSON
	ocCands, err := ParseExternalText(`{
		"agents": {
			"list": [{ "id": "ops", "name": "Ops Buddy", "description": "监控告警值班" }]
		}
	}`, "")
	if err != nil || len(ocCands) != 1 || ocCands[0].Kind != ExternalOpenClaw || ocCands[0].Name != "Ops Buddy" {
		t.Fatalf("OpenClaw text parse failed: cands=%+v err=%v", ocCands, err)
	}

	// 2. Pasted Hermes YAML
	hCands, err := ParseExternalText("model:\n  default: claude-3-5-sonnet\n  provider: anthropic\nagent:\n  name: Hermes Writer\n  toolsets:\n    - web\n    - memory\n", "")
	if err != nil || len(hCands) != 1 || hCands[0].Kind != ExternalHermes || hCands[0].Name != "Hermes Writer" {
		t.Fatalf("Hermes text parse failed: cands=%+v err=%v", hCands, err)
	}

	// 3. Pasted Claude Code agent markdown
	mdCands, err := ParseExternalText("---\nname: PR Reviewer\ndescription: 检查代码变更\ntools: Read, Bash\n---\n先看测试再看实现。\n", "")
	if err != nil || len(mdCands) != 1 || mdCands[0].Kind != ExternalClaudeCode || mdCands[0].Name != "PR Reviewer" {
		t.Fatalf("Markdown agent parse failed: cands=%+v err=%v", mdCands, err)
	}
}

func TestParseExternalPath_AlcoveBot(t *testing.T) {
	dir := t.TempDir()
	store := &Store{Dir: filepath.Join(dir, "bots"), Device: "dev-1"}
	_, err := store.Put(Def{
		ID:       "writer",
		Version:  1,
		Name:     "Writer",
		Source:   SourceSelf,
		Tools:    []string{"memory_*"},
		Triggers: []Trigger{{Kind: "chat"}},
		Hands:    Hands{Sandbox: true},
	}, "---\nname: Writer\n---\n写清晰简洁的文档。\n")
	if err != nil {
		t.Fatal(err)
	}
	archive, filename, err := store.Export("writer")
	if err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(dir, filename)
	if err := os.WriteFile(pkgPath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	cands, err := ParseExternalPath(pkgPath)
	if err != nil || len(cands) != 1 || cands[0].Kind != ExternalAlcoveBot || cands[0].SuggestedID != "writer" {
		t.Fatalf("ParseExternalPath(.alcovebot) = %+v, %v", cands, err)
	}
}

func TestFinalizeCandidate_CapsSoulAndSyncsMentionedTools(t *testing.T) {
	bigBody := strings.Repeat("这是一段很长的人设说明，测试截断和 web_search 以及 bot_make 工具检测。", 400)
	cands, err := ParseExternalText(bigBody, "long-agent")
	if err != nil || len(cands) != 1 {
		t.Fatalf("ParseExternalText: %v", err)
	}
	pkg, err := FinalizeCandidate(cands[0], "long-agent", "长人设", "测试截断")
	if err != nil {
		t.Fatalf("FinalizeCandidate: %v", err)
	}
	soul := pkg.Files["SOUL.md"]
	if len(soul) > MaxSoul {
		t.Fatalf("SOUL.md len = %d > MaxSoul (%d)", len(soul), MaxSoul)
	}
	if !utf8.Valid(soul) {
		t.Fatal("SOUL.md is not valid UTF-8 after truncation")
	}
	if !slices.Contains(pkg.Def.Tools, "web_search") {
		t.Fatalf("mentioned builtin tool web_search not added: %v", pkg.Def.Tools)
	}
	if slices.Contains(pkg.Def.Tools, MakeTool) {
		t.Fatalf("first-party tool %s must never be added to imported bot", MakeTool)
	}
}

func TestUniqueBotID(t *testing.T) {
	taken := map[string]bool{"index": true, "code": true, "maker": true, "openclaw": true}
	if got := UniqueBotID("openclaw", taken); got != "openclaw-2" {
		t.Fatalf("UniqueBotID(openclaw) = %q, want openclaw-2", got)
	}
	if got := UniqueBotID("code", taken); got != "code-imported" {
		t.Fatalf("UniqueBotID(code) = %q, want code-imported", got)
	}
	if got := UniqueBotID("中文名字", taken); got != "imported-bot" {
		t.Fatalf("UniqueBotID(中文名字) = %q, want imported-bot", got)
	}
}
