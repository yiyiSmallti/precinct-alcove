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

func TestImportExternal_CronAndSharedSkills(t *testing.T) {
	home := t.TempDir()

	// 1. OpenClaw: shared skills (~/.openclaw/skills) + workspace skill + cron/jobs.json
	writeTestFile(t, filepath.Join(home, ".openclaw", "openclaw.json"), `{
		"agents": {
			"list": [
				{
					"id": "chief",
					"name": "Chief",
					"workspace": "~/.openclaw/workspaces/chief",
					"skills": ["daily-brief", "github-triage"]
				},
				{
					"id": "scout",
					"name": "Scout",
					"workspace": "~/.openclaw/workspaces/scout"
				}
			]
		}
	}`)
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "SOUL.md"), "整理日程与简报。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "skills", "daily-brief", "SKILL.md"), "---\nname: daily-brief\n---\n工作区版简报。\n")
	// Shared skills under ~/.openclaw/skills/
	writeTestFile(t, filepath.Join(home, ".openclaw", "skills", "daily-brief", "SKILL.md"), "---\nname: daily-brief\n---\n共享版简报（不应覆盖工作区版）。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "skills", "github-triage", "SKILL.md"), "---\nname: github-triage\n---\n整理 GitHub issue。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "scout", "SOUL.md"), "调研竞品。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "cron", "jobs.json"), `{
		"jobs": [
			{
				"id": "morning-brief",
				"name": "晨间简报",
				"agentId": "chief",
				"enabled": true,
				"schedule": { "kind": "cron", "expr": "0 8 * * 1-5", "tz": "Asia/Shanghai" },
				"payload": { "kind": "agentTurn", "message": "汇总今天的会议和待办" }
			},
			{
				"id": "every-2h-check",
				"name": "两小时巡检",
				"agentId": "chief",
				"enabled": false,
				"schedule": { "kind": "every", "everyMs": 7200000 },
				"payload": { "kind": "agentTurn", "message": "检查新告警" }
			},
			{
				"id": "one-shot",
				"name": "一次性提醒",
				"agentId": "chief",
				"schedule": { "kind": "at", "at": "2026-12-25T09:00:00Z" },
				"payload": { "kind": "agentTurn", "message": "发祝福" }
			},
			{
				"id": "scout-weekly",
				"name": "每周竞品动态",
				"agentId": "scout",
				"schedule": { "kind": "cron", "expr": "0 10 * * 1" },
				"payload": { "kind": "agentTurn", "message": "整理上周竞品发布" }
			}
		]
	}`)

	// 2. Hermes: shared ~/.hermes/skills + profile ~/.hermes/profiles/ops + cron/jobs.json
	writeTestFile(t, filepath.Join(home, ".hermes", "skills", "incident-playbook", "SKILL.md"), "---\nname: incident-playbook\n---\n故障响应手册。\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "ops", "config.yaml"), "model:\n  default: claude-3-5-sonnet\nagent:\n  name: Ops Hermes\n  toolsets: [web, memory]\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "ops", "SOUL.md"), "值班巡检助手。\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "ops", "cron", "jobs.json"), `[
		{
			"name": "daily-health",
			"schedule": "0 7 * * *",
			"prompt": "检查核心服务健康状态",
			"state": "scheduled"
		},
		{
			"name": "half-hour-ping",
			"schedule": "every 30m",
			"prompt": "检查队列积压",
			"state": "paused"
		},
		{
			"name": "too-frequent",
			"schedule": "every 5m",
			"prompt": "太频繁了",
			"state": "scheduled"
		},
		{
			"name": "done-once",
			"schedule": "0 9 * * *",
			"prompt": "已跑完",
			"state": "completed"
		}
	]`)

	cands := DiscoverExternalAgents(home)
	byID := map[string]ExternalCandidate{}
	for _, c := range cands {
		byID[c.SuggestedID] = c
	}

	// Verify OpenClaw chief: both workspace & shared skills, workspace wins on collision, 2 schedules imported, 1 skipped
	chief, ok := byID["chief"]
	if !ok {
		t.Fatalf("missing chief candidate; got %v", byID)
	}
	if !slices.Contains(chief.Skills, "daily-brief") || !slices.Contains(chief.Skills, "github-triage") {
		t.Fatalf("chief skills = %v, want daily-brief and github-triage", chief.Skills)
	}
	if !strings.Contains(string(chief.Package.Files["skills/daily-brief/SKILL.md"]), "工作区版简报") {
		t.Fatalf("workspace skill should win over shared skill: %s", string(chief.Package.Files["skills/daily-brief/SKILL.md"]))
	}
	if len(chief.Schedules) != 2 {
		t.Fatalf("chief schedules = %+v, want 2", chief.Schedules)
	}
	if chief.Schedules[0].Cron != "0 8 * * 1-5" || chief.Schedules[0].TZ != "Asia/Shanghai" || chief.Schedules[0].Paused {
		t.Fatalf("unexpected chief schedule[0]: %+v", chief.Schedules[0])
	}
	if chief.Schedules[1].Cron != "0 */2 * * *" || !chief.Schedules[1].Paused {
		t.Fatalf("unexpected chief schedule[1]: %+v", chief.Schedules[1])
	}

	// Verify OpenClaw scout got only its own job
	scout, ok := byID["scout"]
	if !ok || len(scout.Schedules) != 1 || scout.Schedules[0].Card != "每周竞品动态" {
		t.Fatalf("scout schedules = %+v, want 1", scout.Schedules)
	}

	// Verify Hermes ops profile: inherited shared skill + 2 schedules (1 paused), 2 skipped
	ops, ok := byID["hermes-ops"]
	if !ok {
		t.Fatalf("missing hermes-ops candidate; got %v", byID)
	}
	if !slices.Contains(ops.Skills, "incident-playbook") {
		t.Fatalf("hermes-ops did not inherit shared skill: %v", ops.Skills)
	}
	if len(ops.Schedules) != 2 {
		t.Fatalf("hermes-ops schedules = %+v, want 2", ops.Schedules)
	}
	if ops.Schedules[0].Cron != "0 7 * * *" || ops.Schedules[0].Paused {
		t.Fatalf("unexpected ops schedule[0]: %+v", ops.Schedules[0])
	}
	if ops.Schedules[1].Cron != "*/30 * * * *" || !ops.Schedules[1].Paused {
		t.Fatalf("unexpected ops schedule[1]: %+v", ops.Schedules[1])
	}

	// Verify all pass FinalizeCandidate + Stage + Workshop.Check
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
			t.Fatalf("Check(%s) failed: errors=%v", st.ID, chk.Errors)
		}
	}
}

func TestImportExternal_FullMemoryInheritance(t *testing.T) {
	home := t.TempDir()

	// OpenClaw workspace with USER.md, MEMORY.md (with a credential line), core memory, and large dated logs (>32 KiB)
	wsDir := filepath.Join(home, ".openclaw", "workspaces", "chief")
	writeTestFile(t, filepath.Join(home, ".openclaw", "openclaw.json"), `{
		"agents": { "list": [{ "id": "chief", "name": "Chief", "workspace": "~/.openclaw/workspaces/chief" }] }
	}`)
	writeTestFile(t, filepath.Join(wsDir, "SOUL.md"), "主人的幕僚长。\n")
	writeTestFile(t, filepath.Join(wsDir, "USER.md"), "主人偏好简体中文，回复先给结论。\n")
	writeTestFile(t, filepath.Join(wsDir, "MEMORY.md"), "每周五下午整理周报。\nOPENAI_API_KEY=sk-proj-secret1234567890abcdef1234567890\n")
	writeTestFile(t, filepath.Join(wsDir, "memory", "core", "goals.md"), "Q4 目标：完成 Alcove 外部 Agent 迁移。\n")
	writeTestFile(t, filepath.Join(wsDir, "memory", "2026-12-19.md"), "最新日志："+strings.Repeat("今天推进了外部导入功能。", 800)+"\n")
	writeTestFile(t, filepath.Join(wsDir, "memory", "2026-12-01.md"), "早期日志："+strings.Repeat("这是较早的历史记录。", 800)+"\n")

	// Hermes named profile inheriting shared ~/.hermes/memories/MEMORY.md
	writeTestFile(t, filepath.Join(home, ".hermes", "memories", "MEMORY.md"), "全局 Hermes 记忆：喜欢简洁代码。\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "dev", "config.yaml"), "model:\n  default: claude-3-5-sonnet\nagent:\n  name: Dev Hermes\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "dev", "SOUL.md"), "开发搭档。\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "profiles", "dev", "USER.md"), "主力语言是 Go。\n")

	cands := DiscoverExternalAgents(home)
	byID := map[string]ExternalCandidate{}
	for _, c := range cands {
		byID[c.SuggestedID] = c
	}

	chief, ok := byID["chief"]
	if !ok {
		t.Fatalf("missing chief; got %v", byID)
	}
	if chief.MemoryCount != 5 {
		t.Fatalf("chief MemoryCount = %d, want 5 (files: %v)", chief.MemoryCount, chief.Memory.Order)
	}
	if chief.Memory.RedactedLines != 1 {
		t.Fatalf("chief RedactedLines = %d, want 1", chief.Memory.RedactedLines)
	}
	if strings.Contains(chief.Memory.Files["MEMORY.md"], "sk-proj-secret") {
		t.Fatalf("credential was not scrubbed from MEMORY.md: %s", chief.Memory.Files["MEMORY.md"])
	}

	// Apply memory to a bot folder and verify both owner.json and full archive under memory/imported/
	botDir := t.TempDir()
	if err := ApplyImportedMemory(botDir, chief.Memory); err != nil {
		t.Fatalf("ApplyImportedMemory: %v", err)
	}
	// Full archive must contain all 5 files including the older log that overflowed 32 KiB
	for _, rel := range []string{"USER.md", "MEMORY.md", "memory/core/goals.md", "memory/2026-12-19.md", "memory/2026-12-01.md"} {
		raw, err := os.ReadFile(filepath.Join(botDir, "memory", "imported", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing archived memory %s: %v", rel, err)
		}
		if strings.Contains(string(raw), "sk-proj-secret") {
			t.Fatalf("secret leaked into archived %s", rel)
		}
	}
	// owner.json must contain core entries + overflow pointer to memory/imported/
	store := &Store{Dir: filepath.Dir(botDir), Device: "dev-1"}
	// Write a minimal bot.json in botDir so store.Notes can read it
	botID := "chief-mem"
	storeBotDir := filepath.Join(store.Dir, botID)
	if _, err := store.Put(Def{ID: botID, Version: 1, Name: "Chief", Source: SourceImported, Triggers: []Trigger{{Kind: "chat"}}}, "---\nname: Chief\n---\nhello\n"); err != nil {
		t.Fatal(err)
	}
	if err := ApplyImportedMemory(storeBotDir, chief.Memory); err != nil {
		t.Fatal(err)
	}
	notes, err := store.Notes(botID)
	if err != nil {
		t.Fatalf("store.Notes: %v", err)
	}
	ctx := notes.Context()
	if !strings.Contains(ctx, "主人偏好简体中文") || !strings.Contains(ctx, "Q4 目标") {
		t.Fatalf("core memory missing from owner.json context: %s", ctx)
	}
	if !strings.Contains(ctx, "memory/imported/") {
		t.Fatalf("expected overflow pointer to memory/imported/ in owner.json: %s", ctx)
	}

	// Verify Hermes profile inherited both profile USER.md and shared ~/.hermes/memories/MEMORY.md
	dev, ok := byID["hermes-dev"]
	if !ok {
		t.Fatalf("missing hermes-dev; got %v", byID)
	}
	if dev.MemoryCount != 2 {
		t.Fatalf("hermes-dev MemoryCount = %d, want 2 (order: %v)", dev.MemoryCount, dev.Memory.Order)
	}
}

func TestImportExternal_ChannelCredentials(t *testing.T) {
	home := t.TempDir()

	// 1. OpenClaw with Feishu (${ENV} ref), WeCom, Slack, and per-agent bindings
	writeTestFile(t, filepath.Join(home, ".openclaw", ".env"), "FEISHU_APP_SECRET=feishu-sec-987654321\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "openclaw.json"), `{
		"agents": {
			"list": [
				{ "id": "chief", "name": "Chief", "workspace": "~/.openclaw/workspaces/chief" },
				{ "id": "ops", "name": "Ops", "workspace": "~/.openclaw/workspaces/ops" }
			]
		},
		"bindings": [
			{ "agentId": "chief", "match": { "channel": "feishu" } },
			{ "agentId": "chief", "match": { "channel": "wecom" } },
			{ "agentId": "ops", "match": { "channel": "slack" } }
		],
		"channels": {
			"feishu": {
				"enabled": true,
				"appId": "cli_chief_001",
				"appSecret": "${FEISHU_APP_SECRET}",
				"domain": "feishu"
			},
			"wecom": {
				"enabled": true,
				"corpId": "ww_corp_001",
				"agentId": "1000002",
				"secret": "wecom-sec-123456789",
				"token": "cb-tok-123",
				"encodingAesKey": "aes-key-456"
			},
			"slack": {
				"enabled": true,
				"botToken": "xoxb-slack-bot-token",
				"appToken": "xapp-slack-app-token"
			}
		}
	}`)
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "chief", "SOUL.md"), "主人的幕僚长。\n")
	writeTestFile(t, filepath.Join(home, ".openclaw", "workspaces", "ops", "SOUL.md"), "值班助手。\n")

	// 2. Hermes with Feishu, WeCom, and disabled Telegram in .env + config.yaml
	writeTestFile(t, filepath.Join(home, ".hermes", ".env"), strings.Join([]string{
		"FEISHU_APP_ID=cli_hermes_002",
		"FEISHU_APP_SECRET=hermes-feishu-secret",
		"WECOM_CORP_ID=ww_hermes_corp",
		"WECOM_AGENT_ID=1000009",
		"WECOM_SECRET=hermes-wecom-secret",
		"TELEGRAM_BOT_TOKEN=123456:ABCDEF_tg_token",
	}, "\n")+"\n")
	writeTestFile(t, filepath.Join(home, ".hermes", "config.yaml"), `
model:
  default: claude-3-5-sonnet
platforms:
  feishu:
    enabled: true
  wecom:
    enabled: true
  telegram:
    enabled: false
`)
	writeTestFile(t, filepath.Join(home, ".hermes", "SOUL.md"), "Hermes 助手。\n")

	cands := DiscoverExternalAgents(home)
	byID := map[string]ExternalCandidate{}
	for _, c := range cands {
		byID[c.SuggestedID] = c
	}

	// Verify OpenClaw chief got Feishu + WeCom only, with secrets resolved and never leaked into package files
	chief, ok := byID["chief"]
	if !ok {
		t.Fatalf("missing chief; got %v", byID)
	}
	if len(chief.Channels) != 2 {
		t.Fatalf("chief channels = %+v, want 2", chief.Channels)
	}
	var gotFeishu, gotWeCom *ImportedChannel
	for i := range chief.Channels {
		switch chief.Channels[i].Platform {
		case ChannelFeishu:
			gotFeishu = &chief.Channels[i]
		case ChannelWeCom:
			gotWeCom = &chief.Channels[i]
		}
	}
	if gotFeishu == nil || gotFeishu.AppID != "cli_chief_001" || gotFeishu.Token != "feishu-sec-987654321" || !gotFeishu.Native {
		t.Fatalf("unexpected feishu channel: %+v", gotFeishu)
	}
	if gotWeCom == nil || gotWeCom.CorpID != "ww_corp_001" || gotWeCom.AgentID != "1000002" || gotWeCom.Token != "wecom-sec-123456789" || gotWeCom.Native {
		t.Fatalf("unexpected wecom channel: %+v", gotWeCom)
	}
	// Secrets MUST NEVER appear in any package file or public display label
	for name, body := range chief.Package.Files {
		if strings.Contains(string(body), "feishu-sec-987654321") || strings.Contains(string(body), "wecom-sec-123456789") {
			t.Fatalf("channel secret leaked into package file %s", name)
		}
	}
	for _, lbl := range chief.ChannelLabels {
		if strings.Contains(lbl, "feishu-sec") || strings.Contains(lbl, "wecom-sec") {
			t.Fatalf("channel secret leaked into label %q", lbl)
		}
	}

	// Verify OpenClaw ops got Slack only
	ops, ok := byID["ops"]
	if !ok || len(ops.Channels) != 1 || ops.Channels[0].Platform != ChannelSlack || ops.Channels[0].Aux != "xapp-slack-app-token" {
		t.Fatalf("unexpected ops channels: %+v", ops.Channels)
	}

	// Verify Hermes got Feishu (enabled), WeCom (enabled), Telegram (disabled)
	hermes, ok := byID["hermes"]
	if !ok || len(hermes.Channels) != 3 {
		t.Fatalf("hermes channels = %+v, want 3", hermes.Channels)
	}
	for _, ch := range hermes.Channels {
		if ch.Platform == ChannelTelegram && ch.Enabled {
			t.Fatalf("expected Hermes telegram channel to be disabled: %+v", ch)
		}
	}
}
