package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The agent page (设置 › Agent): the coding agents installed on this
// computer as the login shell finds them, one-click install, update and
// uninstall of the common ones, and where each one runs in Alcove.

// agentsState is the agent page's state, and the detection the composer's
// agent menus use.
type agentsState struct {
	report    *agents.Report
	detecting bool
	ops       map[string]*agentOp // by agent id
	confirm   string              // the agent whose uninstall waits for a second click
}

// agentOp is an install, update or uninstall under way or just ended.
type agentOp struct {
	verb    string // 安装, 更新, 卸载
	running bool
	log     []string
	err     string
}

// ensureAgents starts a detection when none was made yet.
func (s *Shell) ensureAgents() {
	if s.agents.report == nil && !s.agents.detecting && !s.isRemote() {
		s.detectAgents()
	}
}

// detectAgents looks the catalog's agents up again, in the background.
func (s *Shell) detectAgents() {
	if s.agents.detecting {
		return
	}
	s.agents.detecting = true
	go func() {
		r := agents.Detect(context.Background())
		s.post(func() {
			s.agents.detecting = false
			s.agents.report = &r
		})
	}()
}

// sessionAgents are the agents a new terminal session can run here: the
// installed ones on this device; Claude Code and Codex on its resident
// host (a remote window that shows it), the ones the host launches
// (app.hostterm), which says itself when one is missing.
func (s *Shell) sessionAgents() []agents.Agent {
	if !s.isRemote() {
		return s.installedAgents()
	}
	a, _ := agents.Get(termsess.Claude)
	b, _ := agents.Get(termsess.Codex)
	return []agents.Agent{a, b}
}

// installedAgents are the agents a terminal session can run on this
// device, in catalog order: those the latest detection found, and Claude
// Code and Codex before the first detection ends (the session itself says
// when its command is missing).
func (s *Shell) installedAgents() []agents.Agent {
	if s.agents.report == nil {
		s.ensureAgents()
		a, _ := agents.Get(termsess.Claude)
		b, _ := agents.Get(termsess.Codex)
		return []agents.Agent{a, b}
	}
	var out []agents.Agent
	for _, st := range s.agents.report.Installed() {
		out = append(out, st.Agent)
	}
	return out
}

// agentsAndRuntimesSettings is the unified Agent settings tab: primary runtime
// picker and installed agents up front, with installable agents and runtime
// internals collapsed by default.
func (s *Shell) agentsAndRuntimesSettings(c *ui.Context, pal *palette) {
	s.primaryRuntimeSettings(c, pal)
	s.agentSettings(c, pal)
	s.runtimeAdvancedSettings(c, pal)
}

func (s *Shell) agentSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	if s.isRemote() {
		ui.Text(c, "Agent 管理只管这台电脑上装的 Agent。先切回本机。").FontSize(12.5).TextColor(t.TextMuted).Padding(0, 2)
		return
	}
	s.ensureAgents()
	st := &s.agents
	if st.report == nil {
		if st.detecting {
			ui.Text(c, "正在检测本机 Agent…").FontSize(12).TextColor(t.TextMuted).Padding(0, 2)
		}
		return
	}
	var installed, others []agents.Status
	otherBusy := false
	for _, a := range st.report.Agents {
		if a.Installed() {
			installed = append(installed, a)
		} else {
			others = append(others, a)
			if op := st.ops[a.ID]; op != nil && (op.running || op.err != "") {
				otherBusy = true
			}
		}
	}
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(0, 2).Children(func() {
			ui.Text(c, fmt.Sprintf("已安装 Agent · %d", len(installed))).FontSize(13).Bold()
			ui.Spacer(c)
			if st.detecting {
				ui.Text(c, "正在检测…").FontSize(12).TextColor(t.TextMuted)
			}
			if smallUsableButton(c, btnSecondary, "重新检测", !st.detecting).Clicked() {
				s.detectAgents()
			}
		})
		cardBox(c, pal, cardPlain).Clip().Children(func() {
			ui.Column(c).Margin(0, 0, -1, 0).Children(func() {
				if len(installed) == 0 {
					ui.Text(c, "暂无").FontSize(12.5).TextColor(t.TextMuted).Padding(14, 16)
				}
				for _, a := range installed {
					s.agentRow(c, pal, a)
				}
			})
		})
	})
	if len(others) > 0 {
		s.collapsibleGroup(c, pal, "agents:installable", "可以安装", fmt.Sprintf("%d 个可选", len(others)), otherBusy, func() {
			for _, a := range others {
				s.agentRow(c, pal, a)
			}
		})
	}
}

func (s *Shell) agentRow(c *ui.Context, pal *palette, a agents.Status) {
	t := c.Theme()
	st := &s.agents
	op := st.ops[a.ID]
	busy := op != nil && op.running
	anyBusy := false
	for _, o := range st.ops {
		anyBusy = anyBusy || o.running
	}
	ui.Column(c).Key("agent:"+a.ID).Padding(12, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			agentMark(c, a.ID, 32)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.Title).FontSize(13.5).FontWeight(600)
					tag(c, pal, a.Vendor)
					if s.agentIsRuntime(a.ID) {
						tag(c, pal, "也可作运行时")
					}
				})
				if !a.Installed() && !a.Supported() {
					ui.Text(c, "当前系统不支持一键安装").FontSize(11.5).TextColor(t.TextMuted)
				}
				if a.Installed() {
					ui.Text(c, agentVersionLine(a)).FontSize(11.5).TextColor(t.TextMuted).Selectable()
				}
			})
			switch {
			case busy:
				status(c, pal, markRun, "正在"+op.verb)
			case !a.Installed():
				b := smallUsableButton(c, btnSecondary, "安装", !(anyBusy || !a.Supported() || !a.HasManager)).Label("安装 " + a.Title)
				if !a.HasManager && a.Supported() {
					b.Tooltip("登录 shell 的 PATH 里没有 " + a.Needs())
				}
				if b.Clicked() && !anyBusy {
					s.agentOp(a, "安装", a.InstallCommand())
				}
			default:
				// Already the newest the registry offers: nothing to update.
				if a.Managed && (a.Latest == "" || a.Outdated()) {
					label := "更新"
					if a.Outdated() {
						label = "更新到 " + a.Latest
					}
					if smallUsableButton(c, btnSecondary, label, !anyBusy).Label("更新 "+a.Title).Clicked() && !anyBusy {
						s.agentOp(a, "更新", a.InstallCommand())
					}
				}
				if a.Managed {
					label := "卸载"
					b := removalButtonIf(c, label, !anyBusy)
					if st.confirm == a.ID {
						label = "确认卸载"
						b = smallUsableButton(c, btnDanger, label, !anyBusy)
					}
					if b.Label(label+" "+a.Title).Clicked() && !anyBusy {
						if st.confirm != a.ID {
							st.confirm = a.ID
						} else {
							st.confirm = ""
							s.agentOp(a, "卸载", a.UninstallCommand())
						}
					}
				}
			}
		})
		// What goes under the row lines up with its text, past the logo.
		ui.Column(c).Padding(0, 0, 0, 44).Gap(6).Children(func() {
			if !a.Installed() && a.Supported() && !a.HasManager {
				ui.Text(c, "需要先装 "+a.Needs()).FontSize(11.5).TextColor(t.TextMuted)
			}
			// An install or update that went through says so, with the
			// version it left; else a click seems to do nothing.
			if op != nil && !op.running && op.err == "" && op.verb != "卸载" && a.Installed() && !st.detecting {
				msg := op.verb + "完成"
				if a.Version != "" {
					msg += "，当前版本 " + a.Version
				}
				ui.Text(c, msg).FontSize(11.5).TextColor(t.Success)
			}
			if op != nil && (op.running || op.err != "") {
				if op.err != "" {
					ui.Text(c, op.verb+"失败："+op.err).FontSize(11.5).TextColor(t.Danger).Selectable()
				}
				if len(op.log) > 0 {
					codeBox(c, pal, strings.Join(op.log, "\n"), true)
				}
			}
		})
	})
}

// agentVersionLine is an installed agent's version and the newest one its
// package manager offers.
func agentVersionLine(a agents.Status) string {
	cur := "当前版本未知"
	if a.Version != "" {
		cur = "当前 " + a.Version
	}
	switch {
	case a.Latest == "":
		return cur
	case a.Version != "" && !a.Outdated():
		return cur + " · 已是最新"
	}
	return cur + " · 最新 " + a.Latest
}

// agentIsRuntime reports whether agent id also runs as an Alcove runtime
// (a plugin's, managed or native).
func (s *Shell) agentIsRuntime(id string) bool {
	want := id
	if id == termsess.Claude {
		want = "claude-code"
	}
	for _, r := range s.runtimeList() {
		if r.Ready && (r.Kind == want || strings.HasPrefix(r.Kind, want+"-")) {
			return true
		}
	}
	return false
}

// agentOp runs an install, update or uninstall of a, keeping the last
// lines of its output, and detects again when it ends.
func (s *Shell) agentOp(a agents.Status, verb, command string) {
	if command == "" {
		return
	}
	st := &s.agents
	if st.ops == nil {
		st.ops = map[string]*agentOp{}
	}
	op := &agentOp{verb: verb, running: true, log: []string{"$ " + command}}
	st.ops[a.ID] = op
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		err := agents.Run(ctx, command, func(line string) {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" {
				return
			}
			s.post(func() {
				op.log = append(op.log, clip(line, 300))
				if len(op.log) > 12 {
					op.log = op.log[len(op.log)-12:]
				}
			})
		})
		s.post(func() {
			op.running = false
			if err != nil {
				op.err = describe(err)
			}
			s.detectAgents()
		})
	}()
}

// agentDestinations are where a task can go on, for 切换 Agent 继续 and
// the new task's runtime menu: the ready runtimes, then the installed
// agents in terminal sessions (this device only), as composer kinds.
func (s *Shell) agentDestinations() []rtOption {
	var out []rtOption
	for _, r := range s.readyRuntimes() {
		out = append(out, rtOption{kind: r.Kind, label: r.Title + runtimeModeSuffix(r.Mode)})
	}
	if !s.isRemote() {
		for _, a := range s.installedAgents() {
			out = append(out, rtOption{kind: draftTerminal + a.ID, label: s.runtimeTitle(draftTerminal + a.ID)})
		}
	}
	return out
}

// destTitle is what a destination kind is called, the runtime's title or
// the agent's.
func (s *Shell) destTitle(kind string) string {
	if p, ok := strings.CutPrefix(kind, draftTerminal); ok {
		return termsess.Title(p)
	}
	return s.runtimeTitle(alrt.NormalizeKind(kind))
}
