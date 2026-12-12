package termsess

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Command is one entry of the conversation view's 「/」 menu (ADR 0014 第 2
// 期): a slash command of the program, its own or one the user wrote.
type Command struct {
	Name        string // without the leading "/"
	Description string
	// Custom is set on the user's own commands (and skills).
	Custom bool
	// Terminal is set on a command that opens a picker or a screen of the
	// TUI's own, which the conversation cannot draw: sending it switches
	// to the terminal view.
	Terminal bool
	// Skill is set on a skill a managed runtime loads for `/name`
	// (RuntimeSkills).
	Skill bool
}

// builtin are the programs' own commands (Claude Code 2.1, Codex 0.174),
// those that open a picker or a screen marked.
var builtin = map[string][]Command{
	Claude: {
		{Name: "add-dir", Description: "加一个可访问的目录"},
		{Name: "agents", Description: "管理子代理", Terminal: true},
		{Name: "clear", Description: "清空对话，开始新的上下文"},
		{Name: "compact", Description: "压缩上下文，可附带要保留的重点"},
		{Name: "config", Description: "打开设置", Terminal: true},
		{Name: "context", Description: "查看上下文用量", Terminal: true},
		{Name: "cost", Description: "查看本次会话的花费和用时", Terminal: true},
		{Name: "doctor", Description: "检查安装和配置", Terminal: true},
		{Name: "export", Description: "导出对话", Terminal: true},
		{Name: "help", Description: "帮助和全部命令", Terminal: true},
		{Name: "hooks", Description: "管理 hooks", Terminal: true},
		{Name: "init", Description: "生成 CLAUDE.md"},
		{Name: "login", Description: "登录或切换账号", Terminal: true},
		{Name: "logout", Description: "退出登录"},
		{Name: "mcp", Description: "管理 MCP 服务器", Terminal: true},
		{Name: "memory", Description: "编辑记忆文件", Terminal: true},
		{Name: "model", Description: "选择模型", Terminal: true},
		{Name: "output-style", Description: "选择输出风格", Terminal: true},
		{Name: "permissions", Description: "管理工具权限", Terminal: true},
		{Name: "plugin", Description: "管理插件", Terminal: true},
		{Name: "resume", Description: "恢复以前的会话", Terminal: true},
		{Name: "review", Description: "审查一个 PR"},
		{Name: "rewind", Description: "回到之前的某一步", Terminal: true},
		{Name: "security-review", Description: "对当前改动做安全审查"},
		{Name: "status", Description: "查看版本、模型和账号", Terminal: true},
		{Name: "theme", Description: "选择主题", Terminal: true},
		{Name: "todos", Description: "查看待办清单"},
		{Name: "usage", Description: "查看用量额度", Terminal: true},
	},
	Codex: {
		{Name: "approvals", Description: "选择不用确认就能做的事", Terminal: true},
		{Name: "compact", Description: "压缩上下文"},
		{Name: "diff", Description: "查看 git 改动", Terminal: true},
		{Name: "init", Description: "生成 AGENTS.md"},
		{Name: "logout", Description: "退出登录"},
		{Name: "mcp", Description: "列出 MCP 工具", Terminal: true},
		{Name: "mention", Description: "提及一个文件", Terminal: true},
		{Name: "model", Description: "选择模型和推理强度", Terminal: true},
		{Name: "new", Description: "开始新对话"},
		{Name: "quit", Description: "退出 Codex"},
		{Name: "resume", Description: "恢复以前的会话", Terminal: true},
		{Name: "review", Description: "审查当前改动", Terminal: true},
		{Name: "status", Description: "查看会话配置和用量", Terminal: true},
	},
	Agy: {
		{Name: "add-dir", Description: "加一个可访问的目录"},
		{Name: "agents", Description: "管理子代理", Terminal: true},
		{Name: "artifact", Description: "打开 Artifact 审阅面板", Terminal: true},
		{Name: "boost", Description: "深度推理模式"},
		{Name: "btw", Description: "在后台问一个旁路问题"},
		{Name: "changelog", Description: "查看更新日志", Terminal: true},
		{Name: "clear", Description: "清空对话，开始新的上下文"},
		{Name: "codesearch", Description: "打开代码搜索面板", Terminal: true},
		{Name: "compact", Description: "压缩上下文，可附带要保留的重点"},
		{Name: "config", Description: "打开设置", Terminal: true},
		{Name: "context", Description: "查看上下文用量", Terminal: true},
		{Name: "copy", Description: "复制最近一条回复"},
		{Name: "credits", Description: "查看剩余额度", Terminal: true},
		{Name: "diff", Description: "查看 git 改动", Terminal: true},
		{Name: "effort", Description: "设置推理强度", Terminal: true},
		{Name: "fork", Description: "从当前对话分叉出新会话"},
		{Name: "goal", Description: "自主运行直到达成目标"},
		{Name: "grill-me", Description: "通过问答访谈对齐方案"},
		{Name: "help", Description: "帮助和快捷键", Terminal: true},
		{Name: "hooks", Description: "查看已加载的 hooks", Terminal: true},
		{Name: "keybindings", Description: "编辑快捷键", Terminal: true},
		{Name: "learn", Description: "沉淀本次会话的规则或技能"},
		{Name: "logout", Description: "退出登录"},
		{Name: "mcp", Description: "管理 MCP 服务器", Terminal: true},
		{Name: "model", Description: "选择模型", Terminal: true},
		{Name: "new", Description: "开始新对话"},
		{Name: "rename", Description: "重命名当前会话"},
		{Name: "resume", Description: "恢复以前的会话", Terminal: true},
		{Name: "rewind", Description: "回退到之前的某一步", Terminal: true},
	},
}

// Commands lists program's commands for a session in dir: its own, then
// the user's (Claude Code's commands and skills, personal and the
// project's; Codex's prompts), by name.
func Commands(program, dir string) []Command {
	var out []Command
	out = append(out, builtin[program]...)
	seen := map[string]bool{}
	for _, c := range out {
		seen[c.Name] = true
	}
	var custom []Command
	add := func(c Command) {
		if c.Name == "" || seen[c.Name] {
			return
		}
		seen[c.Name] = true
		c.Custom = true
		custom = append(custom, c)
	}
	switch program {
	case Claude:
		// The project's first: they win over the user's of the same name.
		for _, root := range []string{filepath.Join(dir, ".claude"), ClaudeHome()} {
			for _, c := range markdownCommands(filepath.Join(root, "commands"), ":", "") {
				add(c)
			}
			for _, c := range skillCommands(filepath.Join(root, "skills")) {
				add(c)
			}
		}
	case Codex:
		for _, c := range markdownCommands(filepath.Join(CodexHome(), "prompts"), "", "prompts:") {
			add(c)
		}
	case Agy:
		home, _ := os.UserHomeDir()
		for _, root := range []string{filepath.Join(dir, ".agents"), filepath.Join(home, ".gemini", "config")} {
			for _, c := range skillCommands(filepath.Join(root, "skills")) {
				add(c)
			}
		}
	}
	sort.Slice(custom, func(i, j int) bool { return custom[i].Name < custom[j].Name })
	return append(out, custom...)
}

// markdownCommands are the *.md files under root as commands: a file's
// path without .md, folders joined by sep ("" takes the top level alone),
// after prefix.
func markdownCommands(root, sep, prefix string) []Command {
	var out []Command
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && sep == "" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		name := strings.TrimSuffix(filepath.ToSlash(rel), ".md")
		if sep != "" {
			name = strings.ReplaceAll(name, "/", sep)
		}
		out = append(out, Command{Name: prefix + name, Description: describeMarkdown(p)})
		return nil
	})
	return out
}

// skillCommands are the skills under root (<name>/SKILL.md), each a
// command of its name.
func skillCommands(root string) []Command {
	var out []Command
	es, _ := os.ReadDir(root)
	for _, e := range es {
		p := filepath.Join(root, e.Name(), "SKILL.md")
		if _, err := os.Stat(p); err != nil {
			continue
		}
		name, desc := e.Name(), ""
		front := frontMatter(p)
		if n := front["name"]; n != "" {
			name = n
		}
		desc = front["description"]
		if desc == "" {
			desc = describeMarkdown(p)
		}
		out = append(out, Command{Name: name, Description: desc})
	}
	return out
}

// runtimeSkillName is a name `/name` can load: lowercase words joined by
// '-', the pattern Index and the adapters match the user's text with.
var runtimeSkillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// RuntimeSkills are the skills a `/name` loads for a turn in Index and the
// managed runtimes' adapters (precinct-index lib/context.js,
// precinct-runtimes adapter/common/context.js): <root>/<folder>/SKILL.md
// under each of roots, named by the folder, the first root with a name
// winning. By name.
func RuntimeSkills(roots ...string) []Command {
	seen := map[string]bool{}
	var out []Command
	for _, root := range roots {
		es, _ := os.ReadDir(root)
		for _, e := range es {
			name := e.Name()
			if !e.IsDir() || seen[name] {
				continue
			}
			p := filepath.Join(root, name, "SKILL.md")
			if fi, err := os.Stat(p); err != nil || fi.IsDir() {
				continue
			}
			// Taken even when its name cannot be typed: a later root's
			// skill of that name is not the one the runtime has.
			seen[name] = true
			if !runtimeSkillName.MatchString(name) {
				continue
			}
			desc := frontMatter(p)["description"]
			if strings.HasPrefix(desc, "|") || strings.HasPrefix(desc, ">") {
				desc = "" // a block scalar: its lines are not read here
			}
			if desc == "" {
				desc = describeMarkdown(p)
			}
			out = append(out, Command{Name: name, Description: desc, Skill: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// describeMarkdown is a command file's description: its front matter's,
// else its first line of text.
func describeMarkdown(p string) string {
	if d := frontMatter(p)["description"]; d != "" {
		return d
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inFront := false
	for i := 0; sc.Scan() && i < 60; i++ {
		l := strings.TrimSpace(sc.Text())
		if i == 0 && l == "---" {
			inFront = true
			continue
		}
		if inFront {
			if l == "---" {
				inFront = false
			}
			continue
		}
		if l = strings.TrimSpace(strings.TrimLeft(l, "#")); l != "" {
			return clipRunes(l, 80)
		}
	}
	return ""
}

// frontMatter reads the simple "key: value" lines of a file's front matter.
func frontMatter(p string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(p)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return out
	}
	for i := 0; sc.Scan() && i < 40; i++ {
		l := sc.Text()
		if strings.TrimSpace(l) == "---" {
			break
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok || strings.HasPrefix(l, " ") {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		out[strings.TrimSpace(k)] = clipRunes(v, 120)
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// OpensTerminal reports whether text, a message about to go to program, is
// one of its commands that open a picker or a screen of its own.
func OpensTerminal(program, text string) bool {
	name, ok := commandName(text)
	if !ok {
		return false
	}
	for _, c := range builtin[program] {
		if c.Name == name {
			return c.Terminal
		}
	}
	return false
}

// commandName is the command a message starts with ("/model" → "model").
func commandName(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", false
	}
	name, _, _ := strings.Cut(text[1:], " ")
	name, _, _ = strings.Cut(name, "\n")
	return name, name != ""
}
