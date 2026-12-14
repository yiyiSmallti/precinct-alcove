package termsess

import (
	"slices"
	"strings"
)

// Options carries selections, never arbitrary command line flags, across the host RPC.
type Options struct {
	Model   string `json:"model,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Sandbox bool   `json:"sandbox,omitempty"`
}

type Choice struct{ Value, Label string }
type Controls struct {
	Model    bool
	ModeFlag string
	Modes    []Choice
	Efforts  []string
}

func StartupControls(program string) Controls {
	c := Controls{Model: true}
	switch program {
	case Agy:
		c.ModeFlag = "--mode"
		c.Modes = []Choice{{"plan", "计划模式"}, {"accept-edits", "自动接受编辑"}, {"auto", "自动模式"}}
		c.Efforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
	case Claude:
		c.ModeFlag = "--permission-mode"
		c.Modes = []Choice{{"plan", "计划模式"}, {"default", "常规权限"}, {"acceptEdits", "自动接受编辑"}}
		c.Efforts = []string{"low", "medium", "high", "xhigh", "max"}
	case Codex:
		c.ModeFlag = "--sandbox"
		c.Modes = []Choice{{"read-only", "只读"}, {"workspace-write", "工作区可写"}}
		c.Efforts = []string{"low", "medium", "high", "xhigh"}
	case "qwen", "gemini":
		c.ModeFlag = "--approval-mode"
		c.Modes = []Choice{{"plan", "计划模式"}, {"default", "常规权限"}, {"auto-edit", "自动接受编辑"}}
	case "opencode", "copilot", "kimi", "aider", "cursor-agent", "droid":
	default:
		return Controls{}
	}
	return c
}

func (o Options) flags(program string) []string {
	c := StartupControls(program)
	var args []string
	if model := strings.TrimSpace(o.Model); c.Model && model != "" && !strings.HasPrefix(model, "-") && !strings.ContainsAny(model, "\x00\r\n") {
		args = append(args, "--model", model)
	}
	for _, m := range c.Modes {
		if m.Value == o.Mode {
			args = append(args, c.ModeFlag, m.Value)
		}
	}
	if slices.Contains(c.Efforts, o.Effort) {
		if program == Codex {
			args = append(args, "-c", "model_reasoning_effort="+tomlString(o.Effort))
		} else {
			args = append(args, "--effort", o.Effort)
		}
	}
	if program == Agy && o.Sandbox {
		args = append(args, "--sandbox")
	}
	return args
}
