// Package agents is the agent page (设置 › Agent): the coding agents
// Alcove knows by name, which of them the user's login shell finds, and
// one-click install, update and uninstall through the package manager each
// agent is published with. An installed agent runs in a terminal session
// (ADR 0014) and can take over a task from another agent (Switch).
//
// Alcove never removes what it did not install the way it would: uninstall
// is offered only when the package manager lists the agent's package; an
// agent from a vendor's install script or another place is the user's to
// remove, and the page says where it is.
package agents

import (
	"runtime"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Package managers an agent is installed with.
const (
	NPM    = "npm"    // npm install -g
	UV     = "uv"     // uv tool install
	Brew   = "brew"   // brew install
	Script = "script" // the vendor's install script; no uninstall
)

// Agent is one coding agent of the catalog.
type Agent struct {
	// ID is the agent's command, as the login shell looks it up; a
	// terminal session's Program.
	ID    string
	Title string
	// Vendor and Home describe it on the page.
	Vendor, Home string
	// Manager and Package are how it is installed: npm's package name,
	// uv's tool, brew's formula, or the install script's URL.
	Manager, Package string
	// Run is what starts it after the command itself ("session" for
	// goose); nil runs the bare command.
	Run []string
	// Prompt is how a first message goes on its command line, with "%s"
	// for the message: {"%s"} for a positional prompt, {"-i", "%s"} for a
	// flag. nil pastes the message once its screen settles.
	Prompt []string
	// Windows is set when the install works on Windows.
	Windows bool
}

// Catalog is the agents the page lists, most used first. Claude Code and
// Codex also run as Alcove runtimes and have conversation views in
// terminal sessions; the rest run in the terminal view.
var Catalog = []Agent{
	{ID: termsess.Claude, Title: "Claude Code", Vendor: "Anthropic", Home: "https://docs.anthropic.com/claude-code",
		Manager: NPM, Package: "@anthropic-ai/claude-code", Prompt: []string{"%s"}, Windows: true},
	{ID: termsess.Codex, Title: "Codex", Vendor: "OpenAI", Home: "https://github.com/openai/codex",
		Manager: NPM, Package: "@openai/codex", Prompt: []string{"%s"}, Windows: true},
	{ID: "gemini", Title: "Gemini CLI", Vendor: "Google", Home: "https://github.com/google-gemini/gemini-cli",
		Manager: NPM, Package: "@google/gemini-cli", Prompt: []string{"-i", "%s"}, Windows: true},
	// Antigravity CLI replaces Gemini CLI for Google's own accounts; its
	// install script puts agy in ~/.local/bin and it updates itself.
	{ID: "agy", Title: "Antigravity CLI", Vendor: "Google", Home: "https://antigravity.google/cli",
		Manager: Script, Package: "https://antigravity.google/cli/install.sh"},
	{ID: "qwen", Title: "Qwen Code", Vendor: "Alibaba", Home: "https://github.com/QwenLM/qwen-code",
		Manager: NPM, Package: "@qwen-code/qwen-code", Prompt: []string{"-i", "%s"}, Windows: true},
	{ID: "copilot", Title: "GitHub Copilot CLI", Vendor: "GitHub", Home: "https://github.com/github/copilot-cli",
		Manager: NPM, Package: "@github/copilot", Prompt: []string{"-i", "%s"}, Windows: true},
	{ID: "opencode", Title: "OpenCode", Vendor: "SST", Home: "https://opencode.ai",
		Manager: NPM, Package: "opencode-ai", Prompt: []string{"--prompt", "%s"}, Windows: true},
	{ID: "crush", Title: "Crush", Vendor: "Charm", Home: "https://github.com/charmbracelet/crush",
		Manager: NPM, Package: "@charmland/crush", Windows: true},
	{ID: "amp", Title: "Amp", Vendor: "Sourcegraph", Home: "https://ampcode.com",
		Manager: NPM, Package: "@sourcegraph/amp", Windows: true},
	{ID: "iflow", Title: "iFlow CLI", Vendor: "iFlow", Home: "https://github.com/iflow-ai/iflow-cli",
		Manager: NPM, Package: "@iflow-ai/iflow-cli", Windows: true},
	{ID: "kimi", Title: "Kimi CLI", Vendor: "Moonshot AI", Home: "https://github.com/MoonshotAI/kimi-cli",
		Manager: UV, Package: "kimi-cli", Windows: true},
	{ID: "aider", Title: "Aider", Vendor: "Aider", Home: "https://aider.chat",
		Manager: UV, Package: "aider-chat", Windows: true},
	{ID: "goose", Title: "Goose", Vendor: "Block", Home: "https://block.github.io/goose",
		Manager: Brew, Package: "block-goose-cli", Run: []string{"session"}},
	{ID: "cursor-agent", Title: "Cursor Agent", Vendor: "Cursor", Home: "https://cursor.com/cli",
		Manager: Script, Package: "https://cursor.com/install", Prompt: []string{"%s"}},
	{ID: "droid", Title: "Droid", Vendor: "Factory", Home: "https://factory.ai",
		Manager: Script, Package: "https://app.factory.ai/cli", Prompt: []string{"%s"}},
}

func init() {
	for _, a := range Catalog {
		termsess.RegisterTitle(a.ID, a.Title)
	}
}

// Get is the catalog's agent of id.
func Get(id string) (Agent, bool) {
	for _, a := range Catalog {
		if a.ID == id {
			return a, true
		}
	}
	return Agent{}, false
}

// Supported reports whether a's install works on this platform.
func (a Agent) Supported() bool { return runtime.GOOS != "windows" || a.Windows }

// Argv is the command line of a terminal session of a: its command, Run,
// and the first message when it takes one there ("" for none).
func (a Agent) Argv(first string) []string {
	argv := append([]string{a.ID}, a.Run...)
	if first == "" || a.Prompt == nil {
		return argv
	}
	for _, p := range a.Prompt {
		if p == "%s" {
			p = first
		}
		argv = append(argv, p)
	}
	return argv
}

// TakesPrompt reports whether a's first message goes on its command line.
func (a Agent) TakesPrompt() bool { return a.Prompt != nil }

// InstallCommand is the shell command that installs (or updates to the
// latest) a.
func (a Agent) InstallCommand() string {
	switch a.Manager {
	case NPM:
		return "npm install -g " + a.Package + "@latest"
	case UV:
		return "uv tool install --upgrade " + a.Package
	case Brew:
		return "brew install " + a.Package + " || brew upgrade " + a.Package
	case Script:
		if runtime.GOOS == "windows" {
			return ""
		}
		return "curl -fsSL " + a.Package + " | bash"
	}
	return ""
}

// UninstallCommand is the shell command that removes a, "" when Alcove
// does not remove it (an install script's).
func (a Agent) UninstallCommand() string {
	switch a.Manager {
	case NPM:
		return "npm uninstall -g " + a.Package
	case UV:
		return "uv tool uninstall " + a.Package
	case Brew:
		return "brew uninstall " + a.Package
	}
	return ""
}

// Needs is the command the install needs on the PATH.
func (a Agent) Needs() string {
	if a.Manager == Script {
		return "curl"
	}
	return a.Manager
}
