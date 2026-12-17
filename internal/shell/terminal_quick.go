package shell

import (
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termconfig"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type quickDraft struct {
	q                 termconfig.Command
	prompt, project   int
	agent, other, err string
	run, remove       bool
}

func quickEditor(q termconfig.Command) *quickDraft {
	d := &quickDraft{q: q, agent: termsess.Claude}
	if q.Agent != "" {
		d.prompt, d.agent = 1, q.Agent
	}
	if q.Project != "" {
		d.project = 1
	}
	return d
}

func (s *Shell) quickMenu(c *ui.Context, v *wsView, a *terminalTools) {
	prefs := s.termPrefs()
	smallButton(c, btnGhost, "快捷命令").PopoverMenuButton(func(m *ui.Menu) {
		for _, q := range prefs.active.Commands {
			if !q.Visible(v.ws.ID) {
				continue
			}
			label := "全局 · "
			if q.Project != "" {
				label = "项目 · "
			}
			label += q.Label
			if q.Agent != "" {
				label += " → " + termsess.Title(q.Agent)
			}
			if m.Item(label).Chosen() {
				a.quick = quickEditor(q)
				a.quick.run = true
			}
		}
		m.Separator()
		if m.Item("新建快捷命令…").Chosen() {
			a.quick = quickEditor(termconfig.Command{Enter: true})
		}
		if m.Item("终端设置…").Chosen() {
			s.page, s.prefs.tab = PageSettings, tabTerminalPage
			s.setSectionOpen("look:terminal", true)
		}
	})
}

func (s *Shell) saveQuick(d *quickDraft, ws string) error {
	p := s.termPrefs().active
	p.Commands = slices.Clone(p.Commands)
	q := d.q
	q.Project = ""
	if d.project == 1 {
		q.Project = ws
	}
	q.Label = strings.TrimSpace(q.Label)
	q.Agent = ""
	if d.prompt == 1 {
		q.Agent = d.agent
	}
	if err := q.Validate(); err != nil && !d.remove {
		return err
	}
	if q.ID == "" {
		q.ID = newID()
		p.Commands = append(p.Commands, q)
	} else {
		i := slices.IndexFunc(p.Commands, func(prev termconfig.Command) bool { return prev.ID == q.ID && prev.Visible(ws) })
		if i < 0 {
			return errors.New("找不到快捷命令")
		}
		if d.remove {
			p.Commands = slices.Delete(p.Commands, i, i+1)
		} else {
			p.Commands[i] = q
		}
	}
	return s.saveTerminalPrefs(p)
}

func (s *Shell) terminalQuickDialog(c *ui.Context, pal *palette, v *wsView, tk *taskView, a *terminalTools) {
	d := a.quick
	cmd := tk != nil && tk.meta.Terminal != nil && tk.meta.Terminal.Shell == "cmd"
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("terminal-quick").Width(480).MaxWidthPercent(92).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip().Label("终端快捷命令")
		ui.Column(c).Padding(20).Gap(12).Children(func() {
			action := "保存"
			switch {
			case d.remove:
				heading(c, "删除「"+d.q.Label+"」？", headingCard)
				action = "确认删除"
			case d.run:
				heading(c, d.q.Label, headingCard)
				action = "发送到终端"
				hint := "发送到当前终端，不追加回车"
				if d.q.Agent != "" {
					hint = "在当前项目新建 " + termsess.Title(d.q.Agent) + " 会话并发送提示"
					if tk != nil && tk.meta.Worktree != nil {
						hint = "在这个终端的独立副本里新建 " + termsess.Title(d.q.Agent) + " 会话并发送提示"
					}
					action = "新建并发送"
				} else if d.q.Enter {
					hint = "发送到当前终端并按回车"
					action = "确认执行"
				}
				ui.Text(c, hint).FontSize(13).TextColor(pal.subtle)
				if d.q.Agent != "" {
					dir := terminalDir(v, tk)
					ui.Text(c, "工作目录 · "+dir).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(dir)
				}
				ui.Scroll(c).Padding(12).MaxHeight(216).Background(pal.code).Radius(radL).Children(func() {
					content := d.q.Text
					if d.q.Agent == "" {
						content = strings.TrimSuffix(d.q.Input(cmd), "\r")
					}
					ui.Text(c, content).Font(pal.mono).FontSize(13).Selectable()
				})
			default:
				heading(c, "终端快捷命令", headingCard)
				textField(c, pal, &d.q.Label, btnM, true).Placeholder("名称").Label("快捷命令名称").AutoFocus()
				segmentPick(c, pal, "quick-scope", "可用范围", &d.project, "全局", "本项目")
				if segmentPick(c, pal, "quick-kind", "发送内容", &d.prompt, "终端命令", "Agent 提示") {
					d.q.Text, d.other = d.other, d.q.Text
				}
				if d.prompt == 1 {
					var choices []string
					for _, agent := range agents.Catalog {
						if agent.Supported() {
							choices = append(choices, agent.ID)
						}
					}
					ui.Select(c, &d.agent, choices).Label("目标 Agent")
				}
				areaField(c.Key(d.prompt), pal, &d.q.Text, btnM, true).Label("快捷命令内容").Lines(4, 8).Placeholder("输入内容，请勿保存密钥")
				if d.prompt == 0 {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &d.q.Enter).Label("追加回车")
						ui.Text(c, "追加回车 · 多行命令合并为一行").FontSize(12).TextColor(pal.subtle)
					})
				}
			}
			if d.err != "" {
				errorNote(c, d.err)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if d.run && button(c, btnSecondary, "编辑").Clicked() {
					d.run = false
					return
				}
				if d.q.ID != "" && !d.run && !d.remove && button(c, btnGhost, "删除").Clicked() {
					d.remove = true
					return
				}
				ui.Spacer(c)
				if button(c, btnGhost, "取消").Clicked() {
					open = false
					return
				}
				if button(c, btnPrimary, action).Clicked() {
					var err error
					if !d.run {
						err = s.saveQuick(d, v.ws.ID)
					} else if err = d.q.Validate(); err == nil {
						if d.q.Agent != "" {
							if agent, ok := agents.Get(d.q.Agent); ok && agent.Supported() {
								s.quickAgent(v, tk, d.q)
							} else {
								err = errors.New("当前平台不支持这个 Agent")
							}
						} else {
							a.term.Send([]byte(d.q.Input(cmd)))
							a.focusTerm = true
						}
					}
					if err != nil {
						d.err = describe(err)
					} else {
						open = false
					}
				}
			})
		})
	})
	if !open {
		a.quick = nil
	}
}

// quickAgent opens a session of the command's agent where the terminal tk
// works, in its own copy of the project when it has one, with the prompt as
// its first message.
func (s *Shell) quickAgent(v *wsView, tk *taskView, q termconfig.Command) *taskView {
	if tk != nil && tk.meta.Worktree != nil {
		if s.isRemote() {
			s.startHostWithOptions(v, q.Agent, q.Text, v.cliOptions(q.Agent, q.Text), nil, tk.meta.ID)
			return nil
		}
		return s.newTerminalIn(v, q.Agent, tk.meta.Worktree, "", "", q.Text)
	}
	return s.newTerminal(v, q.Agent, false, q.Text)
}
