package shell

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type agentEditor struct {
	id, args, env, err, confirm, note string
	pref                              agents.Preferences
	chat, loaded, busy                bool
}

func (s *Shell) editAgent(a agents.Agent) {
	f := &agentEditor{id: a.ID, busy: true}
	s.agents.editor = f
	store := s.App.AgentSettings()
	go func() {
		o, err := store.Load(a.ID)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			f.loaded = true
			f.args, f.env = strings.Join(o.Args, "\n"), strings.Join(o.Env, "\n")
			f.pref = o.Preferences
			f.chat = o.Surface != "terminal"
		})
	}()
}

func agentLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func (s *Shell) agentPreferences(c *ui.Context, pal *palette, a agents.Status) {
	f := s.agents.editor
	if f == nil || f.id != a.ID {
		return
	}
	ui.Column(c).Key("preferences:"+a.ID).Gap(8).Padding(4, 0, 4, 44).Children(func() {
		if f.err != "" {
			errorNote(c, f.err)
		}
		if f.note != "" {
			ui.Text(c, f.note).FontSize(12).TextColor(pal.subtle)
		}
		if f.busy {
			status(c, pal, markRun, "正在处理…")
			return
		}
		if !f.loaded {
			return
		}
		hint := func(label string) { ui.Text(c, label).FontSize(12).TextColor(pal.subtle) }
		flag := func(label string, on *bool) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() { toggle(c, on).Label(label); hint(label) })
		}
		if command := a.VendorInstall(); command != "" && command != a.InstallCommand() && !a.Installed() {
			busy := s.agents.detecting
			for _, op := range s.agents.ops {
				busy = busy || op.running
			}
			label := "使用官方脚本安装"
			if f.confirm == command {
				hint("将运行以下命令")
				codeBox(c, pal, command, true)
				label = "确认运行官方脚本"
			}
			if smallUsableButton(c, btnSecondary, label, !busy).Clicked() && !busy {
				if f.confirm != command {
					f.confirm = command
				} else {
					f.confirm = ""
					s.agentOp(a, "安装", command)
				}
			}
		}
		hint("命令路径或命令名，留空自动检测")
		textField(c, pal, &f.pref.Path, btnM, true).Label("命令路径").Placeholder(a.Executable())
		hint("附加参数，每行一个，无需引号。密钥请用环境变量传入。")
		areaField(c, pal, &f.args, btnM, true).Label("附加参数")
		hint("环境变量，每行一个 NAME=value，仅保存在凭据存储中")
		areaField(c, pal, &f.env, btnM, true).Label("环境变量").Password()
		if _, ok := a.ACP(); ok || termsess.Rich(a.ID) {
			flag("新会话默认使用对话，关闭后使用终端", &f.chat)
			if ok {
				hint("原生对话使用本机 Agent 的账号，需先在终端完成登录。")
			}
		}
		flag("停用此 Agent 的本机命令", &f.pref.Disabled)
		if a.Managed || f.pref.AutoUpdate {
			flag("检测到新版本时自动更新命令行工具", &f.pref.AutoUpdate)
		}
		if path := termsess.StatusPath(a.ID); path != "" {
			hint("终端状态钩子只报告运行、等待和结束。更改前自动备份 " + path)
			ui.Row(c).Wrap().Gap(8).Children(func() {
				for _, action := range []string{"安装状态钩子", "移除状态钩子"} {
					label := action
					if f.confirm == action {
						label = "确认" + action
					}
					if smallButton(c, btnSecondary, label).Clicked() {
						if f.confirm != action {
							f.confirm = action
							continue
						}
						f.confirm, f.err, f.note, f.busy = "", "", "", true
						go func() {
							node, hook, err := s.App.TerminalHook()
							if err == nil {
								err = termsess.ChangeStatusHooks(a.ID, node, hook, action == "安装状态钩子")
							}
							s.post(func() {
								f.busy = false
								if err != nil {
									f.err = describe(err)
								} else {
									f.note = action + "完成，新开终端后生效。"
								}
							})
						}()
					}
				}
			})
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if smallUsableButton(c, btnPrimary, "保存设置", !s.agents.detecting && !f.busy).Clicked() {
				o := agents.LaunchOptions{Preferences: f.pref, Args: agentLines(f.args), Env: agentLines(f.env)}
				o.Path = strings.TrimSpace(o.Path)
				o.Surface = "terminal"
				if f.chat {
					o.Surface = "chat"
				}
				f.busy, f.err = true, ""
				store := s.App.AgentSettings()
				go func() {
					err := store.Save(a.ID, o)
					s.post(func() {
						f.busy = false
						if err != nil {
							f.err = describe(err)
							return
						}
						if s.agents.editor == f {
							s.agents.editor = nil
						}
						s.detectAgents()
					})
				}()
			}
			if smallButton(c, btnGhost, "取消").Clicked() {
				s.agents.editor = nil
			}
		})
	})
}

// Reuse the page's serialized package operations. A failed update or an
// unchanged version must never trigger a detect/update loop.
func (s *Shell) autoUpdateAgent() {
	st := &s.agents
	if s.quitting.Load() || s.isRemote() || st.report == nil {
		return
	}
	for _, op := range st.ops {
		if op.running {
			return
		}
	}
	for _, a := range st.report.Agents {
		if !canAutoUpdate(a) || st.ops[a.ID] != nil {
			continue
		}
		if s.agentInUse(a.ID) {
			continue
		}
		s.agentOp(a, "更新", a.InstallCommand())
		return
	}
}
func (s *Shell) agentInUse(id string) bool {
	for _, v := range s.views {
		for _, tk := range v.tasks {
			if tk.isTerminal() && tk.meta.Terminal.Program == id && tk.term != nil && (tk.term.alive() || tk.term.launching) {
				return true
			}
		}
	}
	return false
}

func canAutoUpdate(a agents.Status) bool {
	return a.Pref.AutoUpdate && !a.Pref.Disabled && a.Pref.Path == "" && a.Managed && a.HasManager && a.Installed() && a.Outdated() && a.Supported() && a.Manager != agents.Script && a.InstallCommand() != a.VendorInstall()
}
