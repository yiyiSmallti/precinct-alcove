package bots

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// External agent kinds supported when importing a bot from another agent's
// configuration (OpenClaw, Hermes, Claude Code, generic agent folders/files,
// or an exported .alcovebot archive).
const (
	ExternalOpenClaw   = "openclaw"
	ExternalHermes     = "hermes"
	ExternalClaudeCode = "claude-code"
	ExternalGeneric    = "generic"
	ExternalAlcoveBot  = "alcovebot"
)

// ExternalCandidate is one bot discovered from or parsed out of an external
// agent's configuration, ready to preview, customize and stage for the
// add-contact confirmation page.
type ExternalCandidate struct {
	Kind          string            `json:"kind"`
	KindLabel     string            `json:"kindLabel"`
	SuggestedID   string            `json:"suggestedId"`
	Name          string            `json:"name"`
	Signature     string            `json:"signature,omitempty"`
	SourcePath    string            `json:"sourcePath,omitempty"`
	ModelHint     string            `json:"modelHint,omitempty"`
	SoulPreview   string            `json:"soulPreview,omitempty"`
	Skills        []string          `json:"skills,omitempty"`
	Schedules     []Trigger         `json:"schedules,omitempty"`
	MemoryCount   int               `json:"memoryCount,omitempty"`
	MemoryBytes   int               `json:"memoryBytes,omitempty"`
	Memory        ImportedMemory    `json:"-"`
	ChannelLabels []string          `json:"channelLabels,omitempty"`
	Channels      []ImportedChannel `json:"-"`
	Tools         []string          `json:"tools,omitempty"`
	Notes         []string          `json:"notes,omitempty"`
	Package       Package           `json:"-"`
}

// ExternalKindLabel returns the display name of an external agent kind.
func ExternalKindLabel(kind string) string {
	switch kind {
	case ExternalOpenClaw:
		return "OpenClaw"
	case ExternalHermes:
		return "Hermes"
	case ExternalClaudeCode:
		return "Claude Code"
	case ExternalAlcoveBot:
		return "Alcove Bot 包"
	default:
		return "通用 Agent 配置"
	}
}

// DiscoverExternalAgents scans standard home-directory locations for external
// agent configurations (~/.openclaw, ~/.hermes, ~/.claude/agents). Missing or
// unreadable directories are skipped quietly.
func DiscoverExternalAgents(homeDir string) []ExternalCandidate {
	if strings.TrimSpace(homeDir) == "" {
		return nil
	}
	var out []ExternalCandidate

	// 1. OpenClaw (~/.openclaw)
	if ocDir := filepath.Join(homeDir, ".openclaw"); dirExists(ocDir) {
		if cands, err := parseOpenClawDir(ocDir, homeDir); err == nil {
			out = append(out, cands...)
		}
	}

	// 2. Hermes (~/.hermes and ~/.hermes/profiles/*)
	if hermesDir := filepath.Join(homeDir, ".hermes"); dirExists(hermesDir) {
		if cands, err := parseHermesRoot(hermesDir); err == nil {
			out = append(out, cands...)
		}
	}

	// 3. Claude Code subagents (~/.claude/agents/*.md)
	if claudeAgents := filepath.Join(homeDir, ".claude", "agents"); dirExists(claudeAgents) {
		if cands, err := parseClaudeAgentsDir(claudeAgents); err == nil {
			out = append(out, cands...)
		}
	}

	return out
}

// ParseExternalPath inspects a user-selected file or folder, detects its
// external agent format (OpenClaw, Hermes, Claude Code, .alcovebot, or generic
// agent workspace/file), and returns one or more candidates.
func ParseExternalPath(target string) ([]ExternalCandidate, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("请先选择一个配置文件或文件夹")
	}
	home, _ := os.UserHomeDir()
	target = expandTilde(target, home)
	fi, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("打不开 %s：%v", target, err)
	}
	if !fi.IsDir() {
		return parseExternalFile(target, home)
	}
	return parseExternalDir(target, home)
}

// ParseExternalText parses pasted configuration text (OpenClaw JSON/JSONC,
// Hermes config.yaml, Claude Code agent Markdown, or generic SOUL.md / JSON /
// YAML) into one or more candidates.
func ParseExternalText(text, hintName string) ([]ExternalCandidate, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("请先粘贴配置内容")
	}
	home, _ := os.UserHomeDir()

	// Try JSON / JSONC first if it looks like a JSON object.
	if strings.HasPrefix(text, "{") {
		if cands, err := parseJSONConfig([]byte(text), "", hintName, home); err == nil && len(cands) > 0 {
			return cands, nil
		}
	}

	// Markdown frontmatter (Claude Code subagent or SOUL.md) or plain Markdown.
	if strings.HasPrefix(text, "---\n") || strings.HasPrefix(text, "---\r\n") || strings.HasPrefix(text, "#") {
		cand, err := parseMarkdownAgent(text, "", hintName)
		if err != nil {
			return nil, err
		}
		return []ExternalCandidate{cand}, nil
	}

	// Try YAML (Hermes config.yaml or generic YAML agent config).
	if m := parseSimpleYAML(text); len(m) > 0 {
		if isHermesYAML(m) {
			cand := buildHermesCandidate(m, "", "", "", "", "", hintName)
			return []ExternalCandidate{cand}, nil
		}
		if cand, ok := buildGenericYAMLCandidate(m, "", hintName); ok {
			return []ExternalCandidate{cand}, nil
		}
	}

	// Fallback: treat pasted text as a SOUL.md persona.
	cand, err := parseMarkdownAgent(text, "", hintName)
	if err != nil {
		return nil, err
	}
	return []ExternalCandidate{cand}, nil
}

// FinalizeCandidate applies the user's chosen id, name and signature to a
// candidate and returns a valid bots.Package ready for Workshop.Stage.
func FinalizeCandidate(c ExternalCandidate, id, name, signature string) (Package, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = c.SuggestedID
	}
	if err := ValidID(id); err != nil {
		return Package{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = c.Name
	}
	name = truncateRunes(name, 40)
	if name == "" {
		return Package{}, errors.New("请给 bot 起一个名字")
	}
	signature = truncateRunes(strings.TrimSpace(signature), 80)

	p := Package{
		Def:   c.Package.Def,
		Files: make(map[string][]byte, len(c.Package.Files)+2),
	}
	for k, v := range c.Package.Files {
		p.Files[k] = append([]byte(nil), v...)
	}
	p.Def.ID = id
	p.Def.Name = name
	p.Def.Signature = signature
	if p.Def.Source == "" || p.Def.Source == SourceFirstParty {
		p.Def.Source = SourceImported
	}
	if p.Def.Version < 1 {
		p.Def.Version = 1
	}
	p.Def.Home = ""

	if c.Kind != ExternalAlcoveBot {
		// Ensure SOUL.md has matching frontmatter name and fits MaxSoul.
		soulRaw := string(p.Files["SOUL.md"])
		soulRaw = setSoulFrontmatterName(soulRaw, name)
		soulRaw = capSoulBytes(soulRaw)
		p.Files["SOUL.md"] = []byte(soulRaw)

		// Ensure any builtin tool referenced in SOUL.md or skills is on the
		// whitelist (except bot_make, which is first-party only).
		p.Def.Tools = syncMentionedTools(p.Def.Tools, soulRaw, p.Files)
	}

	// Ensure at least one smoke example exists so Workshop.Check passes.
	if !hasExamples(p.Files) {
		p.Files["examples/smoke.md"] = []byte(defaultSmokeExample(name))
	}

	if err := Validate(p.Def); err != nil {
		return Package{}, err
	}
	rawDef, err := json.MarshalIndent(p.Def, "", "  ")
	if err != nil {
		return Package{}, err
	}
	p.Files["bot.json"] = rawDef
	p.Digest = packageFilesDigest(p.Files)
	return p, nil
}

// UniqueBotID returns base if unused, otherwise base-2, base-3, etc., always
// satisfying ValidID.
func UniqueBotID(base string, taken map[string]bool) string {
	id := slugifyID(base, "imported-bot")
	if !taken[id] {
		return id
	}
	for i := 2; i < 1000; i++ {
		suffix := fmt.Sprintf("-%d", i)
		prefix := id
		if len(prefix)+len(suffix) > 40 {
			prefix = strings.TrimRight(prefix[:40-len(suffix)], "-")
		}
		cand := prefix + suffix
		if !taken[cand] && ValidID(cand) == nil {
			return cand
		}
	}
	return id
}

// ---- file & directory routing

func parseExternalFile(filePath, home string) ([]ExternalCandidate, error) {
	base := filepath.Base(filePath)
	lower := strings.ToLower(base)
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	// .alcovebot archive
	if strings.HasSuffix(lower, PackageExt) {
		p, err := ReadPackage(raw)
		if err != nil {
			return nil, err
		}
		soulPreview := strings.TrimSpace(string(p.Files["SOUL.md"]))
		var scheds []Trigger
		for _, tr := range p.Def.Triggers {
			if tr.Kind == "schedule" {
				scheds = append(scheds, tr)
			}
		}
		return []ExternalCandidate{{
			Kind:        ExternalAlcoveBot,
			KindLabel:   ExternalKindLabel(ExternalAlcoveBot),
			SuggestedID: p.Def.ID,
			Name:        p.Def.Name,
			Signature:   p.Def.Signature,
			SourcePath:  filePath,
			SoulPreview: soulPreview,
			Skills:      append([]string(nil), p.Def.Skills...),
			Schedules:   scheds,
			Tools:       append([]string(nil), p.Def.Tools...),
			Package:     p,
		}}, nil
	}

	// openclaw.json or generic .json
	if strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".json5") || strings.HasSuffix(lower, ".jsonc") {
		cands, err := parseJSONConfig(raw, filePath, strings.TrimSuffix(base, filepath.Ext(base)), home)
		if err != nil {
			return nil, err
		}
		return cands, nil
	}

	// Hermes config.yaml or generic .yaml / .yml
	if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
		m := parseSimpleYAML(string(raw))
		if len(m) == 0 {
			return nil, fmt.Errorf("无法解析 YAML 文件 %s", base)
		}
		if isHermesYAML(m) || lower == "config.yaml" || lower == "config.yml" {
			dir := filepath.Dir(filePath)
			soul, _ := readFileIfExists(filepath.Join(dir, "SOUL.md"))
			agentsMD, _ := readFileIfExists(filepath.Join(dir, "AGENTS.md"))
			cand := buildHermesCandidate(m, soul, agentsMD, dir, "", filePath, filepath.Base(dir))
			return []ExternalCandidate{cand}, nil
		}
		if cand, ok := buildGenericYAMLCandidate(m, filePath, strings.TrimSuffix(base, filepath.Ext(base))); ok {
			return []ExternalCandidate{cand}, nil
		}
		return nil, fmt.Errorf("文件 %s 里没有识别出 Agent 配置", base)
	}

	// Markdown agent file (Claude Code subagent, SOUL.md, AGENTS.md, CLAUDE.md)
	if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt") {
		hint := strings.TrimSuffix(base, filepath.Ext(base))
		if strings.EqualFold(hint, "SOUL") || strings.EqualFold(hint, "AGENTS") || strings.EqualFold(hint, "CLAUDE") {
			hint = filepath.Base(filepath.Dir(filePath))
		}
		cand, err := parseMarkdownAgent(string(raw), filePath, hint)
		if err != nil {
			return nil, err
		}
		return []ExternalCandidate{cand}, nil
	}

	return nil, fmt.Errorf("不支持的配置文件类型：%s（支持 OpenClaw openclaw.json、Hermes config.yaml、Claude Code agents/*.md、SOUL.md / AGENTS.md 或 .alcovebot）", base)
}

func parseExternalDir(dir, home string) ([]ExternalCandidate, error) {
	// 1. OpenClaw root directory (contains openclaw.json)
	if fileExists(filepath.Join(dir, "openclaw.json")) {
		return parseOpenClawDir(dir, home)
	}

	// 2. Hermes root or profile directory (contains config.yaml / config.yml or profiles/)
	if fileExists(filepath.Join(dir, "config.yaml")) || fileExists(filepath.Join(dir, "config.yml")) || dirExists(filepath.Join(dir, "profiles")) {
		if cands, err := parseHermesRoot(dir); err == nil && len(cands) > 0 {
			return cands, nil
		}
	}

	// 3. Claude Code .claude directory or agents directory
	if dirExists(filepath.Join(dir, "agents")) {
		if cands, err := parseClaudeAgentsDir(filepath.Join(dir, "agents")); err == nil && len(cands) > 0 {
			return cands, nil
		}
	}
	if strings.EqualFold(filepath.Base(dir), "agents") {
		if cands, err := parseClaudeAgentsDir(dir); err == nil && len(cands) > 0 {
			return cands, nil
		}
	}

	// 4. OpenClaw-style or generic workspace directory (SOUL.md / IDENTITY.md / AGENTS.md / CLAUDE.md)
	hasSoul := fileExists(filepath.Join(dir, "SOUL.md"))
	hasIdentity := fileExists(filepath.Join(dir, "IDENTITY.md"))
	hasAgents := fileExists(filepath.Join(dir, "AGENTS.md"))
	hasClaude := fileExists(filepath.Join(dir, "CLAUDE.md"))

	if hasSoul || hasIdentity || hasAgents || hasClaude {
		kind := ExternalGeneric
		if hasIdentity || (hasSoul && hasAgents) {
			kind = ExternalOpenClaw
		} else if hasClaude && !hasSoul {
			kind = ExternalClaudeCode
		}
		cand := buildWorkspaceCandidate(kind, dir, "", filepath.Base(dir), "", "", "", nil, nil, true)
		return []ExternalCandidate{cand}, nil
	}

	// 5. Fallback: directory full of Claude-style agent *.md files
	if cands, err := parseClaudeAgentsDir(dir); err == nil && len(cands) > 0 {
		return cands, nil
	}

	return nil, fmt.Errorf("在 %s 里没有找到 OpenClaw（openclaw.json / SOUL.md）、Hermes（config.yaml / SOUL.md）或 Claude Code（agents/*.md / CLAUDE.md）配置", dir)
}

// ---- OpenClaw parser

type openClawConfig struct {
	Agents struct {
		Defaults struct {
			Workspace string   `json:"workspace"`
			Model     any      `json:"model"`
			Skills    []string `json:"skills"`
		} `json:"defaults"`
		List []openClawAgentEntry `json:"list"`
	} `json:"agents"`
}

type openClawAgentEntry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Role        string   `json:"role"`
	Workspace   string   `json:"workspace"`
	Model       any      `json:"model"`
	Skills      []string `json:"skills"`
	Identity    struct {
		Name   string `json:"name"`
		Emoji  string `json:"emoji"`
		Theme  string `json:"theme"`
		Avatar string `json:"avatar"`
	} `json:"identity"`
}

func parseOpenClawDir(rootDir, home string) ([]ExternalCandidate, error) {
	cfgPath := filepath.Join(rootDir, "openclaw.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		// No openclaw.json, try workspace subdir directly.
		ws := filepath.Join(rootDir, "workspace")
		if dirExists(ws) {
			return []ExternalCandidate{buildWorkspaceCandidate(ExternalOpenClaw, ws, rootDir, "OpenClaw", "", "", "", nil, nil, true)}, nil
		}
		return nil, err
	}
	return parseOpenClawJSON(raw, cfgPath, rootDir, home)
}

func parseOpenClawJSON(raw []byte, sourcePath, rootDir, home string) ([]ExternalCandidate, error) {
	clean := stripJSONCommentsAndTrailingCommas(raw)
	var cfg openClawConfig
	if err := json.Unmarshal(clean, &cfg); err != nil {
		return nil, fmt.Errorf("解析 openclaw.json 失败：%v", err)
	}
	defaultModel := extractOpenClawModel(cfg.Agents.Defaults.Model)
	defaultWS := resolveOpenClawWorkspace(cfg.Agents.Defaults.Workspace, rootDir, home)

	var out []ExternalCandidate
	for i, entry := range cfg.Agents.List {
		ws := resolveOpenClawWorkspace(entry.Workspace, rootDir, home)
		if ws == "" && entry.ID != "" && rootDir != "" {
			// Check conventional ~/.openclaw/workspaces/<id> or workspace-<id>
			for _, sub := range []string{
				filepath.Join(rootDir, "workspaces", entry.ID),
				filepath.Join(rootDir, "workspace-"+entry.ID),
			} {
				if dirExists(sub) {
					ws = sub
					break
				}
			}
		}
		if ws == "" && len(cfg.Agents.List) == 1 {
			ws = defaultWS
		}

		name := firstNonEmptyStr(entry.Identity.Name, entry.Name, entry.ID, "OpenClaw")
		sig := firstNonEmptyStr(entry.Description, entry.Role, entry.Identity.Theme)
		model := firstNonEmptyStr(extractOpenClawModel(entry.Model), defaultModel)
		skills := entry.Skills
		if len(skills) == 0 {
			skills = cfg.Agents.Defaults.Skills
		}
		src := ws
		if src == "" {
			src = sourcePath
		}
		includeUnassigned := len(cfg.Agents.List) == 1 || i == 0
		channels := extractOpenClawChannels(raw, rootDir, ws, entry.ID, includeUnassigned)
		cand := buildWorkspaceCandidate(ExternalOpenClaw, ws, rootDir, name, entry.ID, sig, model, skills, channels, includeUnassigned)
		cand.SourcePath = src
		out = append(out, cand)
	}

	if len(out) == 0 {
		ws := defaultWS
		if ws == "" && rootDir != "" && dirExists(filepath.Join(rootDir, "workspace")) {
			ws = filepath.Join(rootDir, "workspace")
		}
		if ws == "" && rootDir != "" && (fileExists(filepath.Join(rootDir, "SOUL.md")) || fileExists(filepath.Join(rootDir, "AGENTS.md"))) {
			ws = rootDir
		}
		channels := extractOpenClawChannels(raw, rootDir, ws, "", true)
		cand := buildWorkspaceCandidate(ExternalOpenClaw, ws, rootDir, "OpenClaw", "openclaw", "", defaultModel, cfg.Agents.Defaults.Skills, channels, true)
		if ws != "" {
			cand.SourcePath = ws
		} else {
			cand.SourcePath = sourcePath
		}
		out = append(out, cand)
	}

	return out, nil
}

func extractOpenClawModel(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		if p, ok := x["primary"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
		if d, ok := x["default"].(string); ok && strings.TrimSpace(d) != "" {
			return strings.TrimSpace(d)
		}
	}
	return ""
}

func resolveOpenClawWorkspace(ws, rootDir, home string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	ws = expandTilde(ws, home)
	if !filepath.IsAbs(ws) && rootDir != "" {
		ws = filepath.Join(rootDir, ws)
	}
	if dirExists(ws) {
		return ws
	}
	return ""
}

// ---- Hermes parser

func parseHermesRoot(rootDir string) ([]ExternalCandidate, error) {
	var out []ExternalCandidate

	// Root profile (~/.hermes)
	if cand, ok := parseHermesProfileDir(rootDir, "", ""); ok {
		out = append(out, cand)
	}

	// Named profiles (~/.hermes/profiles/<name>)
	profilesDir := filepath.Join(rootDir, "profiles")
	if entries, err := os.ReadDir(profilesDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			pDir := filepath.Join(profilesDir, e.Name())
			if cand, ok := parseHermesProfileDir(pDir, rootDir, e.Name()); ok {
				out = append(out, cand)
			}
		}
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("在 %s 里没有找到 Hermes 的 config.yaml 或 SOUL.md", rootDir)
	}
	return out, nil
}

func parseHermesProfileDir(dir, rootDir, profileName string) (ExternalCandidate, bool) {
	var cfgPath string
	for _, name := range []string{"config.yaml", "config.yml"} {
		p := filepath.Join(dir, name)
		if fileExists(p) {
			cfgPath = p
			break
		}
	}
	soul, hasSoul := readFileIfExists(filepath.Join(dir, "SOUL.md"))
	agentsMD, hasAgents := readFileIfExists(filepath.Join(dir, "AGENTS.md"))
	if cfgPath == "" && !hasSoul && !hasAgents {
		return ExternalCandidate{}, false
	}
	var m map[string]any
	if cfgPath != "" {
		if raw, err := os.ReadFile(cfgPath); err == nil {
			m = parseSimpleYAML(string(raw))
		}
	}
	src := dir
	if cfgPath != "" && !hasSoul {
		src = cfgPath
	}
	return buildHermesCandidate(m, soul, agentsMD, dir, rootDir, src, profileName), true
}

func isHermesYAML(m map[string]any) bool {
	if _, ok := m["model"]; ok {
		if _, ok2 := m["agent"]; ok2 {
			return true
		}
		if _, ok2 := m["display"]; ok2 {
			return true
		}
	}
	if agent, ok := asMap(m["agent"]); ok {
		if _, ok := agent["toolsets"]; ok {
			return true
		}
		if _, ok := agent["personalities"]; ok {
			return true
		}
		if _, ok := agent["max_turns"]; ok {
			return true
		}
	}
	return false
}

func buildHermesCandidate(m map[string]any, soul, agentsMD, dir, rootDir, sourcePath, profileName string) ExternalCandidate {
	var notes []string
	var modelHint string
	if modelMap, ok := asMap(m["model"]); ok {
		defModel := asString(modelMap["default"])
		prov := asString(modelMap["provider"])
		if prov != "" && defModel != "" {
			modelHint = prov + "/" + defModel
		} else {
			modelHint = firstNonEmptyStr(defModel, prov)
		}
	} else if s := asString(m["model"]); s != "" {
		modelHint = s
	}

	var agentName, activePersonality, customPersonalityText string
	var toolsets []string
	if agentMap, ok := asMap(m["agent"]); ok {
		agentName = asString(agentMap["name"])
		toolsets = asStringSlice(agentMap["toolsets"])
		if dispMap, ok := asMap(m["display"]); ok {
			activePersonality = asString(dispMap["personality"])
		}
		if activePersonality != "" {
			if persMap, ok := asMap(agentMap["personalities"]); ok {
				customPersonalityText = asString(persMap[activePersonality])
			}
		}
	}
	if activePersonality == "" {
		if dispMap, ok := asMap(m["display"]); ok {
			activePersonality = asString(dispMap["personality"])
		}
	}

	soulName, soulBody := extractFrontmatterName(soul)
	name := firstNonEmptyStr(soulName, agentName)
	if name == "" {
		if profileName != "" && !strings.EqualFold(profileName, ".hermes") {
			name = "Hermes · " + profileName
		} else {
			name = "Hermes"
		}
	}

	idHint := firstNonEmptyStr(profileName, agentName, soulName, "hermes")
	if profileName != "" && !strings.HasPrefix(strings.ToLower(idHint), "hermes") {
		idHint = "hermes-" + idHint
	}

	var sections []string
	if strings.TrimSpace(soulBody) != "" {
		sections = append(sections, strings.TrimSpace(soulBody))
	}
	if strings.TrimSpace(customPersonalityText) != "" {
		sections = append(sections, fmt.Sprintf("## 人设补充（Hermes %s）\n\n%s", activePersonality, strings.TrimSpace(customPersonalityText)))
	} else if activePersonality != "" && activePersonality != "helpful" && strings.TrimSpace(soulBody) == "" {
		sections = append(sections, fmt.Sprintf("你是一个风格为 %s 的助手。", activePersonality))
	}
	if strings.TrimSpace(agentsMD) != "" {
		sections = append(sections, "## 工作方式（来自 AGENTS.md）\n\n"+strings.TrimSpace(agentsMD))
	}
	if len(sections) == 0 {
		sections = append(sections, fmt.Sprintf("你是 {{name}}，从 Hermes 配置导入的智能助手。"))
	}

	tools := mapExternalTools(toolsets)
	if len(tools) == 0 {
		tools = []string{"web_search", "web_fetch", "memory_*"}
	}

	if modelHint != "" {
		notes = append(notes, fmt.Sprintf("原模型配置为 %s，导入后默认使用 Alcove 当前模型（可在对话栏随时切换）", modelHint))
	}
	if dir != "" && fileExists(filepath.Join(dir, ".env")) {
		notes = append(notes, "出于安全考虑，未导入 .env 中的密钥和环境变量")
	}

	scheds, schedNotes := loadHermesSchedules(dir)
	notes = append(notes, schedNotes...)

	var sharedSkillDirs []string
	var sharedMemoryDirs []string
	if rootDir != "" && rootDir != dir {
		sharedSkillDirs = append(sharedSkillDirs, filepath.Join(rootDir, "skills"))
		sharedMemoryDirs = append(sharedMemoryDirs, rootDir)
	}

	channels := extractHermesChannels(m, dir, rootDir)

	return assembleCandidate(candidateInput{
		kind:             ExternalHermes,
		idHint:           idHint,
		name:             name,
		signature:        deriveSignature("", strings.Join(sections, "\n\n"), "从 Hermes 配置导入的助手"),
		sourcePath:       sourcePath,
		modelHint:        modelHint,
		body:             strings.Join(sections, "\n\n"),
		tools:            tools,
		sourceDir:        dir,
		sharedSkillDirs:  sharedSkillDirs,
		sharedMemoryDirs: sharedMemoryDirs,
		schedules:        scheds,
		channels:         channels,
		notes:            notes,
	})
}

// ---- Claude Code subagents & Markdown parser

func parseClaudeAgentsDir(dir string) ([]ExternalCandidate, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []ExternalCandidate
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		hint := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		cand, err := parseMarkdownAgent(string(raw), p, hint)
		if err != nil {
			continue
		}
		cand.Kind = ExternalClaudeCode
		cand.KindLabel = ExternalKindLabel(ExternalClaudeCode)
		out = append(out, cand)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("在 %s 里没有找到 Markdown agent 配置文件", dir)
	}
	return out, nil
}

func parseMarkdownAgent(raw, sourcePath, hintName string) (ExternalCandidate, error) {
	fm, body := splitMarkdownFrontmatter(raw)
	body = strings.TrimSpace(body)
	if body == "" && len(fm) == 0 {
		return ExternalCandidate{}, errors.New("配置内容为空")
	}

	kind := ExternalGeneric
	if _, hasTools := fm["tools"]; hasTools {
		kind = ExternalClaudeCode
	} else if _, hasDesc := fm["description"]; hasDesc {
		if _, hasModel := fm["model"]; hasModel || strings.Contains(strings.ToLower(sourcePath), ".claude") {
			kind = ExternalClaudeCode
		}
	} else if strings.EqualFold(filepath.Base(sourcePath), "CLAUDE.md") {
		kind = ExternalClaudeCode
	} else if strings.EqualFold(filepath.Base(sourcePath), "SOUL.md") || strings.EqualFold(filepath.Base(sourcePath), "AGENTS.md") {
		if strings.Contains(strings.ToLower(sourcePath), "openclaw") {
			kind = ExternalOpenClaw
		} else if strings.Contains(strings.ToLower(sourcePath), "hermes") {
			kind = ExternalHermes
		}
	}

	name := firstNonEmptyStr(asString(fm["name"]), asString(fm["title"]), firstMarkdownHeading(body), hintName, "导入的助手")
	sig := firstNonEmptyStr(asString(fm["description"]), asString(fm["signature"]))
	modelHint := asString(fm["model"])

	var rawTools []string
	switch v := fm["tools"].(type) {
	case string:
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				rawTools = append(rawTools, p)
			}
		}
	default:
		rawTools = asStringSlice(v)
	}
	tools := mapExternalTools(rawTools)
	if len(tools) == 0 {
		tools = []string{"web_search", "web_fetch", "memory_*"}
	}

	var notes []string
	if modelHint != "" {
		notes = append(notes, fmt.Sprintf("原模型配置为 %s，导入后默认使用 Alcove 当前模型", modelHint))
	}

	if body == "" {
		body = fmt.Sprintf("你是 {{name}}。%s", sig)
	}

	return assembleCandidate(candidateInput{
		kind:       kind,
		idHint:     firstNonEmptyStr(asString(fm["id"]), asString(fm["name"]), hintName, name),
		name:       name,
		signature:  deriveSignature(sig, body, "从外部 Agent 配置导入的助手"),
		sourcePath: sourcePath,
		modelHint:  modelHint,
		body:       body,
		tools:      tools,
		notes:      notes,
	}), nil
}

// ---- Generic JSON / YAML parsers

func parseJSONConfig(raw []byte, sourcePath, hintName, home string) ([]ExternalCandidate, error) {
	clean := stripJSONCommentsAndTrailingCommas(raw)
	var probe map[string]any
	if err := json.Unmarshal(clean, &probe); err != nil {
		return nil, fmt.Errorf("JSON 解析失败：%v", err)
	}
	// OpenClaw config has "agents" or "gateway"
	if _, hasAgents := probe["agents"]; hasAgents {
		rootDir := ""
		if sourcePath != "" {
			rootDir = filepath.Dir(sourcePath)
		}
		return parseOpenClawJSON(raw, sourcePath, rootDir, home)
	}

	// Generic JSON agent config
	name := firstNonEmptyStr(asString(probe["name"]), asString(probe["title"]), asString(probe["id"]), hintName, "导入的助手")
	sig := firstNonEmptyStr(asString(probe["signature"]), asString(probe["description"]), asString(probe["role"]))
	body := firstNonEmptyStr(
		asString(probe["soul"]),
		asString(probe["systemPrompt"]),
		asString(probe["system_prompt"]),
		asString(probe["instructions"]),
		asString(probe["prompt"]),
	)
	if body == "" && sig == "" {
		return nil, errors.New("JSON 里没有找到 agents、soul、systemPrompt 或 instructions 字段")
	}
	if body == "" {
		body = fmt.Sprintf("你是 {{name}}。%s", sig)
	}
	modelHint := firstNonEmptyStr(extractOpenClawModel(probe["model"]), asString(probe["model"]))
	tools := mapExternalTools(asStringSlice(probe["tools"]))
	if len(tools) == 0 {
		tools = []string{"web_search", "web_fetch", "memory_*"}
	}
	var notes []string
	if modelHint != "" {
		notes = append(notes, fmt.Sprintf("原模型配置为 %s，导入后默认使用 Alcove 当前模型", modelHint))
	}

	cand := assembleCandidate(candidateInput{
		kind:       ExternalGeneric,
		idHint:     firstNonEmptyStr(asString(probe["id"]), name),
		name:       name,
		signature:  deriveSignature(sig, body, "从 JSON 配置导入的助手"),
		sourcePath: sourcePath,
		modelHint:  modelHint,
		body:       body,
		tools:      tools,
		notes:      notes,
	})
	return []ExternalCandidate{cand}, nil
}

func buildGenericYAMLCandidate(m map[string]any, sourcePath, hintName string) (ExternalCandidate, bool) {
	name := firstNonEmptyStr(asString(m["name"]), asString(m["title"]), asString(m["id"]), hintName)
	sig := firstNonEmptyStr(asString(m["signature"]), asString(m["description"]), asString(m["role"]))
	body := firstNonEmptyStr(
		asString(m["soul"]),
		asString(m["system_prompt"]),
		asString(m["systemPrompt"]),
		asString(m["instructions"]),
		asString(m["prompt"]),
	)
	if body == "" && sig == "" {
		return ExternalCandidate{}, false
	}
	if name == "" {
		name = "导入的助手"
	}
	if body == "" {
		body = fmt.Sprintf("你是 {{name}}。%s", sig)
	}
	modelHint := asString(m["model"])
	tools := mapExternalTools(asStringSlice(m["tools"]))
	if len(tools) == 0 {
		tools = []string{"web_search", "web_fetch", "memory_*"}
	}
	var notes []string
	if modelHint != "" {
		notes = append(notes, fmt.Sprintf("原模型配置为 %s，导入后默认使用 Alcove 当前模型", modelHint))
	}
	return assembleCandidate(candidateInput{
		kind:       ExternalGeneric,
		idHint:     firstNonEmptyStr(asString(m["id"]), name),
		name:       name,
		signature:  deriveSignature(sig, body, "从 YAML 配置导入的助手"),
		sourcePath: sourcePath,
		modelHint:  modelHint,
		body:       body,
		tools:      tools,
		notes:      notes,
	}), true
}

// ---- Workspace candidate builder (OpenClaw / generic folder)

func buildWorkspaceCandidate(kind, wsDir, rootDir, nameHint, idHint, sigHint, modelHint string, declaredSkills []string, channels []ImportedChannel, includeUnassigned bool) ExternalCandidate {
	var soul, identity, agentsMD, claudeMD string
	if wsDir != "" {
		soul, _ = readFileIfExists(filepath.Join(wsDir, "SOUL.md"))
		identity, _ = readFileIfExists(filepath.Join(wsDir, "IDENTITY.md"))
		agentsMD, _ = readFileIfExists(filepath.Join(wsDir, "AGENTS.md"))
		claudeMD, _ = readFileIfExists(filepath.Join(wsDir, "CLAUDE.md"))
	}

	idMeta := parseIdentityMD(identity)
	soulName, soulBody := extractFrontmatterName(soul)

	name := firstNonEmptyStr(idMeta.name, soulName, nameHint, "导入的助手")
	sig := firstNonEmptyStr(sigHint, idMeta.vibe, idMeta.creature)

	var sections []string
	if strings.TrimSpace(soulBody) != "" {
		sections = append(sections, strings.TrimSpace(soulBody))
	}
	if strings.TrimSpace(identity) != "" && strings.TrimSpace(soulBody) == "" {
		sections = append(sections, strings.TrimSpace(identity))
	}
	if strings.TrimSpace(agentsMD) != "" {
		sections = append(sections, "## 工作方式（来自 AGENTS.md）\n\n"+strings.TrimSpace(agentsMD))
	}
	if strings.TrimSpace(claudeMD) != "" {
		sections = append(sections, "## 项目与工作规范（来自 CLAUDE.md）\n\n"+strings.TrimSpace(claudeMD))
	}
	if len(sections) == 0 {
		sections = append(sections, fmt.Sprintf("你是 {{name}}，从 %s 配置导入的助手。", ExternalKindLabel(kind)))
	}

	var notes []string
	if modelHint != "" {
		notes = append(notes, fmt.Sprintf("原模型配置为 %s，导入后默认使用 Alcove 当前模型（可在对话栏随时切换）", modelHint))
	}
	if wsDir != "" {
		if fileExists(filepath.Join(wsDir, ".env")) {
			notes = append(notes, "出于安全考虑，未导入 .env 中的密钥和环境变量")
		}
	}
	if len(declaredSkills) > 0 {
		notes = append(notes, fmt.Sprintf("原配置声明了技能：%s（工作区及共享目录中的 SKILL.md 已一并打包）", strings.Join(declaredSkills, "、")))
	}

	var scheds []Trigger
	if kind == ExternalOpenClaw {
		var schedNotes []string
		scheds, schedNotes = loadOpenClawSchedules(rootDir, wsDir, idHint, includeUnassigned)
		notes = append(notes, schedNotes...)
	}

	var sharedSkillDirs []string
	var sharedMemoryDirs []string
	if rootDir != "" && rootDir != wsDir {
		sharedSkillDirs = append(sharedSkillDirs, filepath.Join(rootDir, "skills"))
		if includeUnassigned {
			sharedMemoryDirs = append(sharedMemoryDirs, rootDir)
		}
	}

	tools := []string{"web_search", "web_fetch", "memory_*"}
	if kind == ExternalClaudeCode {
		tools = append(tools, "sandbox_*")
	}

	return assembleCandidate(candidateInput{
		kind:             kind,
		idHint:           firstNonEmptyStr(idHint, nameHint, name),
		name:             name,
		signature:        deriveSignature(sig, strings.Join(sections, "\n\n"), fmt.Sprintf("从 %s 导入的助手", ExternalKindLabel(kind))),
		sourcePath:       wsDir,
		modelHint:        modelHint,
		body:             strings.Join(sections, "\n\n"),
		tools:            tools,
		sourceDir:        wsDir,
		sharedSkillDirs:  sharedSkillDirs,
		sharedMemoryDirs: sharedMemoryDirs,
		declaredSkills:   declaredSkills,
		schedules:        scheds,
		channels:         channels,
		notes:            notes,
	})
}

// ---- Assembly into a valid bots.Package

type candidateInput struct {
	kind             string
	idHint           string
	name             string
	signature        string
	sourcePath       string
	modelHint        string
	body             string
	tools            []string
	sourceDir        string
	sharedSkillDirs  []string
	sharedMemoryDirs []string
	declaredSkills   []string
	schedules        []Trigger
	channels         []ImportedChannel
	notes            []string
}

func assembleCandidate(in candidateInput) ExternalCandidate {
	name := truncateRunes(strings.TrimSpace(in.name), 40)
	if name == "" {
		name = "导入的助手"
	}
	sig := truncateRunes(strings.TrimSpace(in.signature), 80)
	id := slugifyID(in.idHint, slugifyID(in.kind+"-bot", "imported-bot"))

	files := map[string][]byte{}
	notes := append([]string(nil), in.notes...)

	// Copy safe skills/<name>/* from sourceDir and sharedSkillDirs.
	var skillRefs []string
	var skillNames []string
	seenSkills := map[string]bool{}
	const maxSkillsBytes = 4 << 20 // 4 MB budget for imported skills
	var totalBytes int64

	copySkillDir := func(rawName, skDir string) {
		skName := slugifyID(rawName, "")
		if skName == "" || seenSkills[skName] {
			return
		}
		if !fileExists(filepath.Join(skDir, "SKILL.md")) {
			return
		}
		copied := 0
		_ = filepath.WalkDir(skDir, func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if de.IsDir() {
				if strings.HasPrefix(de.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !de.Type().IsRegular() || strings.HasPrefix(de.Name(), ".") {
				return nil
			}
			rel, err := filepath.Rel(skDir, p)
			if err != nil {
				return nil
			}
			pkgRel := path.Join("skills", skName, filepath.ToSlash(rel))
			if !sharedPath(pkgRel) {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil || int64(len(data))+totalBytes > maxSkillsBytes {
				return nil
			}
			files[pkgRel] = data
			totalBytes += int64(len(data))
			copied++
			return nil
		})
		if copied > 0 && files[path.Join("skills", skName, "SKILL.md")] != nil {
			seenSkills[skName] = true
			skillRefs = append(skillRefs, "skills/"+skName)
			skillNames = append(skillNames, skName)
		}
	}

	scanSkillsRoot := func(skillsRoot string, filter []string) {
		if skillsRoot == "" || !dirExists(skillsRoot) {
			return
		}
		if len(filter) > 0 {
			for _, want := range filter {
				want = strings.TrimSpace(want)
				if want == "" {
					continue
				}
				if p := filepath.Join(skillsRoot, want); dirExists(p) {
					copySkillDir(want, p)
				}
			}
			return
		}
		entries, err := os.ReadDir(skillsRoot)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			copySkillDir(e.Name(), filepath.Join(skillsRoot, e.Name()))
		}
	}

	if in.sourceDir != "" {
		scanSkillsRoot(filepath.Join(in.sourceDir, "skills"), nil)
		// Copy avatar.png if present and small.
		if av, err := os.ReadFile(filepath.Join(in.sourceDir, "avatar.png")); err == nil && len(av) > 0 && len(av) <= 2<<20 {
			files["avatar.png"] = av
		}
	}
	for _, sharedRoot := range in.sharedSkillDirs {
		scanSkillsRoot(sharedRoot, in.declaredSkills)
	}

	mem := collectExternalMemory(in.sourceDir, in.sharedMemoryDirs...)
	if !mem.Empty() {
		notes = append(notes, fmt.Sprintf("检测到 %d 个记忆文件（共 %s），将完整继承到新 bot 的 memory/", len(mem.Files), formatMemoryBytes(mem.TotalBytes)))
		if mem.RedactedLines > 0 {
			notes = append(notes, fmt.Sprintf("已在继承记忆中自动过滤 %d 行疑似凭据内容", mem.RedactedLines))
		}
	}

	var channelLabels []string
	var nativeLabels []string
	var vaultedLabels []string
	for _, ch := range in.channels {
		lbl := ch.DisplayLabel()
		channelLabels = append(channelLabels, lbl)
		if ch.Native {
			nativeLabels = append(nativeLabels, lbl)
		} else {
			vaultedLabels = append(vaultedLabels, lbl)
		}
	}
	if len(nativeLabels) > 0 {
		notes = append(notes, fmt.Sprintf("检测到通道绑定：%s，确认后将自动绑定到新 bot 并把凭据存入钥匙串", strings.Join(nativeLabels, "、")))
	}
	if len(vaultedLabels) > 0 {
		notes = append(notes, fmt.Sprintf("检测到 %s 凭据，密钥将安全存入钥匙串（当前 Alcove 原生聊天通道支持飞书/Lark、Telegram、Slack、Discord 与 Webhook，企业微信凭据已保留供后续复用）", strings.Join(vaultedLabels, "、")))
	}

	// Build SOUL.md with Alcove frontmatter and enforce MaxSoul.
	soul := setSoulFrontmatterName(in.body, name)
	if len(soul) > MaxSoul {
		soul = capSoulBytes(soul)
		notes = append(notes, "原配置正文超过 16 KiB，已按 Alcove SOUL.md 上限自动截断")
	}
	files["SOUL.md"] = []byte(soul)

	// Build BOT.md provenance spec.
	var spec strings.Builder
	fmt.Fprintf(&spec, "# %s\n\n", name)
	fmt.Fprintf(&spec, "- 来源：%s\n", ExternalKindLabel(in.kind))
	if in.sourcePath != "" {
		fmt.Fprintf(&spec, "- 路径：`%s`\n", in.sourcePath)
	}
	if in.modelHint != "" {
		fmt.Fprintf(&spec, "- 原模型：%s\n", in.modelHint)
	}
	if len(skillNames) > 0 {
		fmt.Fprintf(&spec, "- 导入技能：%s\n", strings.Join(skillNames, "、"))
	}
	if len(in.schedules) > 0 {
		fmt.Fprintf(&spec, "- 导入定时：%d 条\n", len(in.schedules))
	}
	if !mem.Empty() {
		fmt.Fprintf(&spec, "- 继承记忆：%d 个文件（%s）\n", len(mem.Files), formatMemoryBytes(mem.TotalBytes))
	}
	if len(channelLabels) > 0 {
		fmt.Fprintf(&spec, "- 绑定通道：%s\n", strings.Join(channelLabels, "、"))
	}
	if len(notes) > 0 {
		spec.WriteString("\n## 导入说明\n")
		for _, n := range notes {
			fmt.Fprintf(&spec, "- %s\n", n)
		}
	}
	files["BOT.md"] = []byte(spec.String())
	files["examples/smoke.md"] = []byte(defaultSmokeExample(name))

	tools := dedupeStrings(in.tools)
	tools = syncMentionedTools(tools, soul, files)

	triggers := []Trigger{{Kind: "chat"}, {Kind: "card"}}
	triggers = append(triggers, in.schedules...)

	def := Def{
		ID:        id,
		Version:   1,
		Name:      name,
		Signature: sig,
		Source:    SourceImported,
		Brain:     Brain{Runtime: "index", Credential: "default", Model: "default"},
		Skills:    skillRefs,
		Tools:     tools,
		Triggers:  triggers,
		Hands:     Hands{Sandbox: true, Devices: "home", Workspaces: "none", Concurrency: 1},
	}
	if files["avatar.png"] != nil {
		def.Avatar = "avatar.png"
	}
	rawDef, _ := json.MarshalIndent(def, "", "  ")
	files["bot.json"] = rawDef

	pkg := Package{
		Def:    def,
		Files:  files,
		Digest: packageFilesDigest(files),
	}

	return ExternalCandidate{
		Kind:          in.kind,
		KindLabel:     ExternalKindLabel(in.kind),
		SuggestedID:   id,
		Name:          name,
		Signature:     sig,
		SourcePath:    in.sourcePath,
		ModelHint:     in.modelHint,
		SoulPreview:   strings.TrimSpace(in.body),
		Skills:        skillNames,
		Schedules:     append([]Trigger(nil), in.schedules...),
		MemoryCount:   len(mem.Files),
		MemoryBytes:   mem.TotalBytes,
		Memory:        mem,
		ChannelLabels: channelLabels,
		Channels:      append([]ImportedChannel(nil), in.channels...),
		Tools:         tools,
		Notes:         notes,
		Package:       pkg,
	}
}

func formatMemoryBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// ---- Tool mapping & safety helpers

func mapExternalTools(raw []string) []string {
	var out []string
	add := func(ts ...string) {
		for _, t := range ts {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	for _, r := range raw {
		low := strings.ToLower(strings.TrimSpace(r))
		if low == "" {
			continue
		}
		switch {
		case low == "all" || low == "*":
			add("web_search", "web_fetch", "browser_*", "memory_*", "sandbox_*")
		case low == "web" || low == "websearch" || low == "web_search" || low == "search":
			add("web_search", "web_fetch")
		case low == "webfetch" || low == "web_fetch" || low == "fetch":
			add("web_fetch")
		case low == "browser" || strings.HasPrefix(low, "browser"):
			add("browser_*")
		case low == "memory" || strings.HasPrefix(low, "memory"):
			add("memory_*")
		case low == "todo" || strings.HasPrefix(low, "todo"):
			add("todo_*")
		case low == "schedule" || low == "cron" || strings.HasPrefix(low, "schedule"):
			add("schedule_*")
		case low == "terminal" || low == "shell" || low == "bash" || low == "file" || low == "files" ||
			low == "read" || low == "write" || low == "edit" || low == "glob" || low == "grep" ||
			low == "code" || strings.HasPrefix(low, "sandbox"):
			add("sandbox_*")
		default:
			if toolRe.MatchString(low) && builtinMatch(low) && low != MakeTool {
				add(low)
			}
		}
	}
	return out
}

// syncMentionedTools adds any Alcove builtin tool name (except bot_make)
// mentioned verbatim in SOUL.md or skills/*/SKILL.md so Workshop.Check does
// not fail on imported instructions.
func syncMentionedTools(tools []string, soul string, files map[string][]byte) []string {
	out := append([]string(nil), tools...)
	scan := func(text string) {
		for _, m := range toolNameRe.FindAllString(text, -1) {
			if m == MakeTool {
				continue
			}
			if knownTool(m, nil) && !Allowed(out, m) {
				out = append(out, m)
			}
		}
	}
	scan(soul)
	for k, v := range files {
		if strings.HasPrefix(k, "skills/") && strings.HasSuffix(k, "/SKILL.md") {
			scan(string(v))
		}
	}
	return dedupeStrings(out)
}

func defaultSmokeExample(name string) string {
	return fmt.Sprintf("---\ntrigger: chat\ninput: 你好，请简单介绍一下你自己。\nexpect: %s\n---\n\n确认导入后的 bot 能正常按设定回应。\n", name)
}

func hasExamples(files map[string][]byte) bool {
	for k := range files {
		if strings.HasPrefix(k, "examples/") && strings.HasSuffix(k, ".md") {
			return true
		}
	}
	return false
}

func packageFilesDigest(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(files[k])
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---- Markdown / IDENTITY.md / SOUL.md helpers

type identityMeta struct {
	name     string
	creature string
	vibe     string
	emoji    string
}

var mdFieldRe = regexp.MustCompile(`(?i)^\s*[-*]?\s*\*{0,2}(name|creature|role|vibe|theme|emoji)\*{0,2}\s*[:：]\s*(.+?)\s*$`)

func parseIdentityMD(raw string) identityMeta {
	var m identityMeta
	for _, line := range strings.Split(raw, "\n") {
		sub := mdFieldRe.FindStringSubmatch(line)
		if len(sub) != 3 {
			continue
		}
		val := strings.Trim(strings.TrimSpace(sub[2]), "*_`\"'")
		if val == "" || strings.HasPrefix(val, "(") && strings.HasSuffix(val, ")") {
			continue
		}
		switch strings.ToLower(sub[1]) {
		case "name":
			if m.name == "" {
				m.name = val
			}
		case "creature", "role":
			if m.creature == "" {
				m.creature = val
			}
		case "vibe", "theme":
			if m.vibe == "" {
				m.vibe = val
			}
		case "emoji":
			if m.emoji == "" {
				m.emoji = val
			}
		}
	}
	return m
}

func splitMarkdownFrontmatter(raw string) (map[string]any, string) {
	if !strings.HasPrefix(raw, "---\n") && !strings.HasPrefix(raw, "---\r\n") {
		return nil, raw
	}
	rest := raw[3:]
	rest = strings.TrimPrefix(rest, "\r")
	rest = strings.TrimPrefix(rest, "\n")
	lines := strings.Split(rest, "\n")
	endIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return nil, raw
	}
	fmText := strings.Join(lines[:endIdx], "\n")
	body := strings.Join(lines[endIdx+1:], "\n")
	return parseSimpleYAML(fmText), body
}

func extractFrontmatterName(raw string) (name, body string) {
	fm, rest := splitMarkdownFrontmatter(raw)
	if fm != nil {
		return asString(fm["name"]), rest
	}
	return "", raw
}

func setSoulFrontmatterName(raw, name string) string {
	_, body := splitMarkdownFrontmatter(raw)
	body = strings.TrimSpace(body)
	quoted := name
	if strings.ContainsAny(name, ":#'\"\n") {
		quoted = fmt.Sprintf("%q", name)
	}
	return fmt.Sprintf("---\nname: %s\n---\n\n%s\n", quoted, body)
}

func capSoulBytes(soul string) string {
	if len(soul) <= MaxSoul {
		return soul
	}
	const notice = "\n\n（注：原配置超出 16 KiB，已截断）\n"
	limit := MaxSoul - len(notice)
	if limit < 0 {
		limit = MaxSoul
	}
	cut := soul[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return strings.TrimRight(cut, "\r\n") + notice
}

func firstMarkdownHeading(body string) string {
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			t = strings.TrimSpace(strings.TrimLeft(t, "#"))
			// Skip generic filenames like "SOUL.md" or "Personality"
			low := strings.ToLower(t)
			if t != "" && !strings.HasPrefix(low, "soul") && !strings.HasPrefix(low, "agents") &&
				low != "personality" && low != "identity" && low != "instructions" {
				return truncateRunes(t, 40)
			}
		}
	}
	return ""
}

func deriveSignature(explicit, body, fallback string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return truncateRunes(firstLine(s), 80)
	}
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "<!--") || strings.HasPrefix(t, "---") {
			continue
		}
		t = strings.TrimLeft(t, "-*•> ")
		t = strings.ReplaceAll(t, "**", "")
		t = strings.TrimSpace(t)
		if len([]rune(t)) >= 4 {
			return truncateRunes(t, 80)
		}
	}
	return truncateRunes(fallback, 80)
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// ---- Pure-Go JSONC stripper & lightweight YAML parser

// stripJSONCommentsAndTrailingCommas strips // comments, /* */ comments, and
// trailing commas before } or ] while preserving string literals.
func stripJSONCommentsAndTrailingCommas(in []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(len(in))
	inStr := false
	esc := false
	for i := 0; i < len(in); i++ {
		ch := in[i]
		if inStr {
			buf.WriteByte(ch)
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			buf.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(in) {
			if in[i+1] == '/' {
				for i < len(in) && in[i] != '\n' {
					i++
				}
				if i < len(in) {
					buf.WriteByte('\n')
				}
				continue
			}
			if in[i+1] == '*' {
				i += 2
				for i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		buf.WriteByte(ch)
	}

	// Second pass: drop trailing commas before } or ].
	src := buf.Bytes()
	var out bytes.Buffer
	out.Grow(len(src))
	inStr = false
	esc = false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inStr {
			out.WriteByte(ch)
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			out.WriteByte(ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue
			}
		}
		out.WriteByte(ch)
	}
	return out.Bytes()
}

// parseSimpleYAML parses the subset of YAML used by Hermes config.yaml and
// Markdown frontmatter: nested mappings, string/inline lists, quoted strings,
// comments, and multiline block scalars (|, >, |-, >-).
func parseSimpleYAML(text string) map[string]any {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	root, _ := parseYAMLMap(lines, 0, 0)
	return root
}

func yamlIndent(line string) int {
	n := 0
	for _, r := range line {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func stripYAMLComment(val string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(val); i++ {
		switch val[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || val[i-1] == ' ' || val[i-1] == '\t') {
				return strings.TrimSpace(val[:i])
			}
		}
	}
	return strings.TrimSpace(val)
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func parseYAMLInlineList(val string) []string {
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return nil
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := unquoteYAML(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseYAMLMap(lines []string, start, minIndent int) (map[string]any, int) {
	m := map[string]any{}
	i := start
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}
		ind := yamlIndent(raw)
		if ind < minIndent {
			break
		}
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			break
		}
		k, rest, ok := strings.Cut(trimmed, ":")
		if !ok {
			i++
			continue
		}
		key := unquoteYAML(strings.TrimSpace(k))
		val := stripYAMLComment(strings.TrimSpace(rest))
		i++

		// Multiline block scalar (|, >, |-, >-)
		if val == "|" || val == ">" || val == "|-" || val == ">-" || val == "|+" || val == ">+" {
			fold := strings.HasPrefix(val, ">")
			var block []string
			blockIndent := -1
			for i < len(lines) {
				l := lines[i]
				if strings.TrimSpace(l) == "" {
					block = append(block, "")
					i++
					continue
				}
				li := yamlIndent(l)
				if li <= ind {
					break
				}
				if blockIndent < 0 {
					blockIndent = li
				}
				if li >= blockIndent {
					block = append(block, strings.TrimLeft(l, " \t"))
				} else {
					block = append(block, strings.TrimSpace(l))
				}
				i++
			}
			for len(block) > 0 && block[len(block)-1] == "" {
				block = block[:len(block)-1]
			}
			if fold {
				m[key] = strings.Join(block, " ")
			} else {
				m[key] = strings.Join(block, "\n")
			}
			continue
		}

		// Inline list: [a, b]
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			m[key] = parseYAMLInlineList(val)
			continue
		}

		// Empty value: nested map or list on subsequent indented lines
		if val == "" {
			next := i
			for next < len(lines) && (strings.TrimSpace(lines[next]) == "" || strings.HasPrefix(strings.TrimSpace(lines[next]), "#")) {
				next++
			}
			if next < len(lines) && yamlIndent(lines[next]) > ind {
				nt := strings.TrimSpace(lines[next])
				if strings.HasPrefix(nt, "- ") || nt == "-" {
					var list []string
					listIndent := yamlIndent(lines[next])
					i = next
					for i < len(lines) {
						lt := strings.TrimSpace(lines[i])
						if lt == "" || strings.HasPrefix(lt, "#") {
							i++
							continue
						}
						if yamlIndent(lines[i]) < listIndent || (!strings.HasPrefix(lt, "- ") && lt != "-") {
							break
						}
						item := stripYAMLComment(strings.TrimSpace(strings.TrimPrefix(lt, "-")))
						if item != "" {
							list = append(list, unquoteYAML(item))
						}
						i++
					}
					m[key] = list
				} else {
					sub, nextIdx := parseYAMLMap(lines, next, yamlIndent(lines[next]))
					m[key] = sub
					i = nextIdx
				}
			} else {
				m[key] = ""
			}
			continue
		}

		m[key] = unquoteYAML(val)
	}
	return m, i
}

// ---- General small utilities

func slugifyID(s, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r) || r == '.' || r == '/':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = fallback
	}
	if out == IndexID || out == "code" || out == "maker" {
		out += "-imported"
	}
	if len(out) > 40 {
		out = strings.TrimRight(out[:40], "-")
	}
	if ValidID(out) != nil {
		return fallback
	}
	return out
}

func truncateRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return strings.TrimSpace(string(rs[:max]))
}

func firstNonEmptyStr(xs ...string) string {
	for _, x := range xs {
		if t := strings.TrimSpace(x); t != "" {
			return t
		}
	}
	return ""
}

func dedupeStrings(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func readFileIfExists(p string) (string, bool) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func asStringSlice(v any) []string {
	switch xs := v.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, x := range xs {
			if s := asString(x); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if s := strings.TrimSpace(xs); s != "" {
			return []string{s}
		}
	}
	return nil
}
