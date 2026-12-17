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

type ACPLaunch struct {
	Command   string
	Args, Env []string
}

func (a Agent) ACP() (ACPLaunch, bool) {
	spec, ok := acpLaunches[a.ID]
	if spec.Command == "" {
		spec.Command = a.Executable()
	}
	return spec, ok
}

var acpLaunches = map[string]ACPLaunch{
	"gemini":       {Args: []string{"--acp", "--approval-mode", "default"}, Env: []string{"NO_BROWSER=true"}},
	"opencode":     {Args: []string{"acp"}, Env: []string{"OPENCODE_CLIENT=acp", "OPENCODE_ENABLE_QUESTION_TOOL=false"}},
	"opencode2":    {Args: []string{"acp"}, Env: []string{"OPENCODE_CLIENT=acp", "OPENCODE_ENABLE_QUESTION_TOOL=false"}},
	"goose":        {Args: []string{"acp"}},
	"kimi":         {Args: []string{"acp"}, Env: []string{"KIMI_CODE_NO_AUTO_UPDATE=1"}},
	"qwen":         {Args: []string{"--acp"}},
	"cline":        {Args: []string{"--acp"}, Env: []string{"CLINE_SESSION_BACKEND_MODE=local"}},
	"copilot":      {Args: []string{"--acp"}},
	"cursor-agent": {Args: []string{"--disable-auto-update", "acp"}},
	"agy":          {Args: []string{"acp"}, Env: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}},
	"aug":          {Args: []string{"--acp"}},
	"codebuddy":    {Args: []string{"--acp"}},
	"devin":        {Args: []string{"acp", "--process-model", "in-process"}},
	"droid":        {Args: []string{"exec", "--output-format", "acp"}, Env: []string{"DROID_DISABLE_AUTO_UPDATE=true", "FACTORY_DROID_AUTO_UPDATE_ENABLED=false"}},
	"dsh":          {Command: "dsh", Args: []string{"--profile", "acp"}},
	"hermes":       {Args: []string{"acp"}},
	"kilo":         {Args: []string{"acp"}, Env: []string{"KILO_ENABLE_QUESTION_TOOL=false"}},
	"kiro":         {Args: []string{"acp", "--agent-engine", "v3", "--auth-method", "cli"}},
	"mimo-code":    {Args: []string{"acp"}, Env: []string{"MIMOCODE_ENABLE_QUESTION_TOOL=false"}},
	"qoder-cn":     {Args: []string{"--acp"}},
	"grok":         {Args: []string{"agent", "stdio"}},
	"omp":          {Args: []string{"acp"}, Env: []string{"PI_NO_PTY=1"}},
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
