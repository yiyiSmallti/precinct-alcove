package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	separated   = []string{"--", "%s"}
	interactive = []string{"--prompt-interactive", "%s"}
)

// A vendor's installation page is the fallback where there is no supported
// unattended installer. Stable IDs keep existing terminal records readable.
var additionalAgents = []Agent{
	{ID: "claude-agent-teams", Title: "Claude Agent Teams", Vendor: "Orca", Command: "orca", Aliases: []string{"orca-dev", "orca-ide"}, Requires: []string{"claude"}, Run: []string{"claude-teams"}, Home: "https://code.claude.com/docs/en/agent-teams"},
	{ID: "codebuddy", Title: "CodeBuddy", Vendor: "腾讯", Aliases: []string{"cbc"}, Prompt: separated, Manager: NPM, Package: "@tencent-ai/codebuddy-code", Windows: true, Home: "https://www.codebuddy.ai/cli"},
	{ID: "openclaude", Title: "OpenClaude", Vendor: "GitLawb", Prompt: separated, Home: "https://openclaude.gitlawb.com/"},
	{ID: "autohand", Title: "Autohand Code", Vendor: "Autohand", Home: "https://github.com/autohandai/code-cli"},
	{ID: "opencode2", Title: "OpenCode 2", Vendor: "OpenCode", Run: []string{"--standalone"}, Prompt: []string{"--prompt", "%s"}, Home: "https://opencode.ai/v2/docs/"},
	{ID: "mimo-code", Title: "MiMo Code", Vendor: "小米", Command: "mimo", Prompt: []string{"--prompt", "%s"}, Manager: Script, Package: "https://mimo.xiaomi.com/install", WinScript: "https://mimo.xiaomi.com/install.ps1", Home: "https://mimo.xiaomi.com/coder"},
	{ID: "minimax-code", Title: "MiniMax Code", Vendor: "MiniMax", Command: "mcode", Prompt: separated, Home: "https://agent.minimax.io/download"},
	{ID: "pi", Title: "Pi", Vendor: "Pi", Prompt: []string{"%s"}, Home: "https://pi.dev"},
	{ID: "omp", Title: "OMP", Vendor: "Oh My Pi", Prompt: separated, Home: "https://omp.sh"},
	{ID: "qoder", Title: "Qoder CLI", Vendor: "Qoder", Command: "qodercli", Aliases: []string{"qoder"}, Prompt: interactive, Home: "https://docs.qoder.com/cli/overview"},
	{ID: "qoder-cn", Title: "Qoder CLI 中国版", Vendor: "Qoder", Command: "qoderclicn", Aliases: []string{"qodercn"}, Prompt: interactive, Manager: Script, Package: "https://qoder.com.cn/install", WinScript: "https://qoder.com.cn/install.ps1", Home: "https://docs.qoder.cn/cli/overview"},
	{ID: "kilo", Title: "Kilocode", Vendor: "Kilo", Manager: Script, Package: "https://kilo.ai/cli/install", Home: "https://kilo.ai/docs/cli"},
	{ID: "kiro", Title: "Kiro", Vendor: "AWS", Command: "kiro-cli", Run: []string{"chat", "--tui"}, Manager: Script, Package: "https://cli.kiro.dev/install", Home: "https://kiro.dev/docs/cli/"},
	{ID: "aug", Title: "Auggie", Vendor: "Augment", Command: "auggie", Manager: NPM, Package: "@augmentcode/auggie", Windows: true, Home: "https://docs.augmentcode.com/cli/overview"},
	{ID: "cline", Title: "Cline", Vendor: "Cline", Manager: NPM, Package: "cline", Windows: true, Home: "https://docs.cline.bot/cline-cli/overview"},
	{ID: "codebuff", Title: "Codebuff", Vendor: "Codebuff", Home: "https://www.codebuff.com/docs/help/quick-start"},
	{ID: "freebuff", Title: "Freebuff", Vendor: "Codebuff", Home: "https://freebuff.com/cli"},
	{ID: "command-code", Title: "Command Code", Vendor: "Command Code", Prompt: separated, Home: "https://commandcode.ai/docs/quickstart"},
	{ID: "continue", Title: "Continue", Vendor: "Continue", Command: "cn", Home: "https://docs.continue.dev/cli/quickstart"},
	{ID: "mistral-vibe", Title: "Mistral Vibe", Vendor: "Mistral", Command: "vibe", Aliases: []string{"mistral-vibe"}, Manager: UV, Package: "mistral-vibe", Windows: true, Home: "https://github.com/mistralai/mistral-vibe"},
	{ID: "rovo", Title: "Rovo Dev", Vendor: "Atlassian", Command: "acli", Run: []string{"rovodev", "run"}, Home: "https://support.atlassian.com/rovo/docs/install-and-run-rovo-dev-cli-on-your-device/"},
	{ID: "hermes", Title: "Hermes", Vendor: "Nous Research", Run: []string{"--tui"}, Prompt: []string{"--query", "%s"}, Manager: Script, Package: "https://hermes-agent.nousresearch.com/install.sh", Home: "https://hermes-agent.nousresearch.com/docs/"},
	{ID: "openclaw", Title: "OpenClaw", Vendor: "OpenClaw", Manager: NPM, Package: "openclaw", Windows: true, Home: "https://github.com/openclaw/openclaw"},
	{ID: "grok", Title: "Grok", Vendor: "xAI", Prompt: separated, Home: "https://x.ai/cli"},
	{ID: "devin", Title: "Devin", Vendor: "Cognition", Prompt: separated, Manager: Script, Package: "https://cli.devin.ai/install.sh", WinScript: "https://cli.devin.ai/install.ps1", Home: "https://devin.ai/cli"},
	{ID: "ante", Title: "Ante", Vendor: "Antigma Labs", Home: "https://github.com/AntigmaLabs/ante-preview"},
	{ID: "trae", Title: "Trae", Vendor: "字节跳动", Command: "traecli", Prompt: separated, Home: "https://docs.trae.cn/cli_get-started-with-trae-cli"},
	{ID: "muse", Title: "Muse", Vendor: "Meta", Home: "https://dev.meta.ai/docs/muse-code"},
	{ID: "zcode", Title: "ZCode", Vendor: "智谱", Home: "https://zcode.z.ai/en/docs"},
	{ID: "prime-agent", Title: "Prime Agent", Vendor: "Prime Intellect", Prompt: separated, Home: "https://github.com/PrimeIntellect-ai/prime-agent"},
	{ID: "dsh", Title: "DeepSeek Harness", Vendor: "DeepSeek", Command: "dsh-tui", Aliases: []string{"dst"}, Run: []string{"."}, Manager: NPM, Package: "@deepseek-ai/dsh", Windows: true, Home: "https://deepseek-harness.github.io/deepseek-harness/"},
	{ID: "reasonix", Title: "Reasonix", Vendor: "Reasonix", Home: "https://github.com/esengine/DeepSeek-Reasonix"},
	{ID: "jcode", Title: "Jcode", Vendor: "Jcode", Home: "https://github.com/1jehuang/jcode"},
}

func canonicalID(id string) string {
	switch id {
	case "antigravity":
		return "agy"
	case "cursor":
		return "cursor-agent"
	case "qwen-code":
		return "qwen"
	}
	return id
}

func (a Agent) Executable() string {
	if a.Command != "" {
		return a.Command
	}
	return a.ID
}

func (a Agent) Resolve(path, override string) string {
	if a.ID == "claude-agent-teams" && runtime.GOOS == "windows" {
		return ""
	}
	for _, req := range a.Requires {
		if LookPath(req, path) == "" {
			return ""
		}
	}
	if override != "" {
		if !filepath.IsAbs(override) {
			return LookPath(override, path)
		}
		if st, err := os.Stat(override); err == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0111 != 0) {
			return override
		}
		return ""
	}
	for _, name := range append([]string{a.Executable()}, a.Aliases...) {
		if p := LookPath(name, path); p != "" {
			return p
		}
	}
	return ""
}

// ACPLaunch is how an agent serves ACP over stdio.
type ACPLaunch struct {
	Command   string
	Args, Env []string
	// MinVersions are the oldest releases whose ACP works, one for each
	// release line; none when any will do.
	MinVersions []string
	// VersionArgs replace --version's lone use where it goes elsewhere.
	VersionArgs []string
	// AskMode is the session mode that asks before what changes things. An
	// agent whose own default may not ask is put in it at each start;
	// AskConfig is the option that holds it when that is not its mode, and
	// may be missing from older releases, which ask anyway.
	AskMode, AskConfig string
}

// Needs is the version l wants of a command that says it is version, ""
// when that one will do or is not known.
func (l ACPLaunch) Needs(version string) string {
	nums, _ := splitVersion(version)
	if len(nums) == 0 || len(l.MinVersions) == 0 {
		return ""
	}
	// Dated releases (2026.10.21) and numbered ones are lines of their own.
	dated := func(major int) bool { return major >= 2000 }
	need := l.MinVersions[0]
	for _, m := range l.MinVersions[1:] {
		line, _ := splitVersion(m)
		if dated(line[0]) == dated(nums[0]) && line[0] <= nums[0] {
			need = m
		}
	}
	if CompareVersions(version, need) >= 0 {
		return ""
	}
	return need
}

func (a Agent) ACP() (ACPLaunch, bool) {
	spec, ok := acpLaunches[a.ID]
	if spec.Command == "" {
		spec.Command = a.Executable()
	}
	return spec, ok
}

var acpLaunches = map[string]ACPLaunch{
	"gemini":       {Args: []string{"--acp", "--approval-mode", "default"}, Env: []string{"NO_BROWSER=true"}, MinVersions: []string{"0.68.0"}},
	"opencode":     {Args: []string{"acp"}, Env: []string{"OPENCODE_CLIENT=acp", "OPENCODE_ENABLE_QUESTION_TOOL=false"}, MinVersions: []string{"1.18.31", "2.0.14"}},
	"opencode2":    {Args: []string{"acp"}, Env: []string{"OPENCODE_CLIENT=acp", "OPENCODE_ENABLE_QUESTION_TOOL=false"}, MinVersions: []string{"2.0.14"}},
	"goose":        {Args: []string{"acp"}, MinVersions: []string{"1.42.0"}, AskMode: "approve"},
	"kimi":         {Args: []string{"acp"}, Env: []string{"KIMI_CODE_NO_AUTO_UPDATE=1"}, MinVersions: []string{"2.5.0"}, AskMode: "default"},
	"qwen":         {Args: []string{"--acp"}, MinVersions: []string{"0.16.0"}, AskMode: "default"},
	"cline":        {Args: []string{"--acp"}, Env: []string{"CLINE_SESSION_BACKEND_MODE=local"}, MinVersions: []string{"3.0.66"}},
	"copilot":      {Args: []string{"--acp"}, MinVersions: []string{"1.0.88"}, AskMode: "off", AskConfig: "allow_all"},
	"cursor-agent": {Args: []string{"--disable-auto-update", "acp"}, MinVersions: []string{"2.0.13", "2026.10.21"}},
	"agy":          {Args: []string{"acp"}, Env: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}, MinVersions: []string{"1.5.5"}, AskMode: "default"},
	"aug":          {Args: []string{"--acp"}, MinVersions: []string{"1.2.0"}},
	"codebuddy":    {Args: []string{"--acp"}, MinVersions: []string{"2.121.0"}, AskMode: "default"},
	"devin":        {Args: []string{"acp", "--process-model", "in-process"}, MinVersions: []string{"3000.14.30821"}, AskMode: "ask"},
	"droid":        {Args: []string{"exec", "--output-format", "acp"}, Env: []string{"DROID_DISABLE_AUTO_UPDATE=true", "FACTORY_DROID_AUTO_UPDATE_ENABLED=false"}, MinVersions: []string{"0.236.0"}, AskMode: "normal"},
	"dsh":          {Command: "dsh", Args: []string{"--profile", "acp"}, MinVersions: []string{"0.2.0"}},
	"hermes":       {Args: []string{"acp"}, MinVersions: []string{"0.23.0"}, VersionArgs: []string{"acp", "--version"}, AskMode: "ask"},
	"kilo":         {Args: []string{"acp"}, Env: []string{"KILO_ENABLE_QUESTION_TOOL=false"}},
	"kiro":         {Args: []string{"acp", "--agent-engine", "v3", "--auth-method", "cli"}, MinVersions: []string{"3.1.0"}},
	"mimo-code":    {Args: []string{"acp"}, Env: []string{"MIMOCODE_ENABLE_QUESTION_TOOL=false"}},
	"qoder-cn":     {Args: []string{"--acp"}},
	"grok":         {Args: []string{"agent", "stdio"}},
	"omp":          {Args: []string{"acp"}, Env: []string{"PI_NO_PTY=1"}, MinVersions: []string{"17.0.5"}},
}

func reservedPrompt(s string) bool {
	switch s {
	case "exec", "acp", "app-server", "app", "ppt", "login", "logout", "update", "help", "provider", "plugin", "mcp", "init":
		return true
	}
	return false
}
func (a Agent) InlinePrompt(first string) bool {
	if !a.TakesPrompt() || first == "" || len(first) > 24000 {
		return false
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(first, "\r\n\t\x1b&|<>()^%!") {
		return false
	}
	return true
}

// VendorInstall is an explicit alternative for agents which Alcove can
// also install through a package manager. Never use scripts for auto-update.
func (a Agent) VendorInstall() string {
	if runtime.GOOS == "windows" {
		url := map[string]string{
			"claude": "https://claude.ai/install.ps1",
			"codex":  "https://chatgpt.com/codex/install.ps1",
			"goose":  "https://raw.githubusercontent.com/aaif-goose/goose/main/download_cli.ps1",
			"qwen":   "https://qwen-code-assets.oss-cn-hangzhou.aliyuncs.com/installation/install-qwen-standalone.ps1",
		}[a.ID]
		if url == "" {
			return ""
		}
		return "Invoke-RestMethod '" + url + "' | Invoke-Expression"
	}
	switch a.ID {
	case "claude":
		return "curl -fsSL https://claude.ai/install.sh | bash"
	case "codex":
		return "curl -fsSL https://chatgpt.com/codex/install.sh | sh"
	case "kimi":
		return "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash"
	case "goose":
		return "curl -fsSL https://github.com/aaif-goose/goose/releases/download/stable/download_cli.sh | bash"
	case "opencode":
		return "curl -fsSL https://opencode.ai/install | bash"
	case "copilot":
		return "curl -fsSL https://gh.io/copilot-install | bash"
	case "qwen":
		return "curl -fsSL https://qwen-code-assets.oss-cn-hangzhou.aliyuncs.com/installation/install-qwen-standalone.sh | bash"
	}
	return ""
}
