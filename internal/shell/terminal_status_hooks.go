package shell

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Alcove's status hooks in the terminal agents' own configuration
// (termsess.ManagedHooks): on by default, put in the first time Alcove opens
// such an agent and again when they went missing, off for good once the
// user turns them off in 设置 › 执行者. Where no hook tells a session's state,
// its header says the state may be off.

// autoStatusHooks puts the hooks in by itself. Tests run with the user's
// home: they turn it on only where they set one of their own.
var autoStatusHooks = !testing.Testing()

// statusHookUI is what the window shows of them.
type statusHookUI struct {
	// notes are first installs not yet acknowledged, one per program.
	notes []termsess.Ensured
	// policies are read once and again after each change, by program.
	policies map[string]termsess.HookPolicy
	busy     bool
	err      string
}

// statusHookFiles is where the hooks are kept, nil without an App.
func (s *Shell) statusHookFiles() *termsess.ManagedHooks {
	if s.App == nil {
		return nil
	}
	return s.App.StatusHooks()
}

func (s *Shell) hookPolicy(program string) termsess.HookPolicy {
	st := &s.statusHooks
	if p, ok := st.policies[program]; ok {
		return p
	}
	m := s.statusHookFiles()
	if m == nil {
		return termsess.HookPolicy{AllOn: true, ProgramOn: true}
	}
	if st.policies == nil {
		st.policies = map[string]termsess.HookPolicy{}
	}
	p := m.Policy(program)
	st.policies[program] = p
	return p
}

// hooksEnsured takes what an ensure did (UI thread).
func (s *Shell) hooksEnsured(rs ...termsess.Ensured) {
	st := &s.statusHooks
	st.policies = nil
	for _, r := range rs {
		if !r.First {
			continue
		}
		seen := false
		for _, n := range st.notes {
			seen = seen || n.Program == r.Program
		}
		if !seen {
			st.notes = append(st.notes, r)
		}
	}
}

// ensureStatusHooks puts program's hooks in before it starts, so that this
// very session reports through them (called on the UI thread while the
// program's launch is made, as the hook script is written there).
func (s *Shell) ensureStatusHooks(program, node, script string) {
	if !autoStatusHooks || !termsess.Supported(program) {
		return
	}
	if m := s.statusHookFiles(); m != nil {
		s.hooksEnsured(m.Ensure(program, node, script))
	}
}

// startStatusHooks checks the hooks of the agents that ran on this computer
// once Alcove starts, in the background.
func (s *Shell) startStatusHooks() {
	m := s.statusHookFiles()
	if !autoStatusHooks || m == nil {
		return
	}
	appRef := s.App
	go func() {
		node, script, err := appRef.TerminalHook()
		if err != nil || node == "" {
			return
		}
		rs := m.EnsureFound(node, script)
		s.post(func() { s.hooksEnsured(rs...) })
	}()
}

func hookAgentTitle(program string) string {
	if a, ok := agents.Get(program); ok {
		return tx(a.Title)
	}
	return termsess.Title(program)
}

// statusHookBanner is the one quiet line a first install leaves: which file
// changed, and where to turn it off.
func (s *Shell) statusHookBanner(c *ui.Context, pal *palette) {
	st := &s.statusHooks
	if len(st.notes) == 0 {
		return
	}
	n := st.notes[0]
	t := c.Theme()
	ui.Row(c).Key("status-hook-note:"+n.Program).Padding(8, 12, 8, 16).Gap(8).AlignItems(ui.Center).
		Background(t.Accent.Alpha(0.08).Over(pal.content)).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Accent.Alpha(0.18)).Children(func() {
		ui.Icon(c, icBulb).Size(15, 15).TextColor(t.Accent).Shrink(0)
		ui.Text(c, fmt.Sprintf(tx("已为 %s 装好状态钩子，Alcove 能分辨它在运行、等你确认、等你输入、本轮结束还是出错。改了 %s（原文件已备份）；不需要可在 设置 › 执行者 里关掉。"),
			hookAgentTitle(n.Program), shortHomePaths(strings.Join(n.Wrote, "、")))).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0).Selectable()
		if smallButton(c, btnSecondary, tx("知道了")).Clicked() {
			st.notes = st.notes[1:]
		}
		if smallButton(c, btnGhost, tx("去设置")).Clicked() {
			st.notes = st.notes[1:]
			s.jumpSetting(tabAgents, "", "")
		}
	})
}

// setStatusHooks turns the hooks of every agent (program "") or of one on
// or off, in the background.
func (s *Shell) setStatusHooks(program string, on bool) {
	st := &s.statusHooks
	m := s.statusHookFiles()
	if m == nil || st.busy {
		return
	}
	st.busy, st.err = true, ""
	appRef := s.App
	go func() {
		node, script, err := appRef.TerminalHook()
		if err == nil && script == "" {
			err = fmt.Errorf("%s", tx("此环境无法配置状态钩子"))
		}
		if err == nil {
			if program == "" {
				err = m.SetAll(on, node, script)
			} else {
				err = m.SetProgram(program, on, node, script)
			}
		}
		s.post(func() {
			st.busy, st.policies = false, nil
			if err != nil {
				st.err = describe(err)
			}
		})
	}()
}

// statusHookSettings is the switch for every agent's hooks, under the list
// of agents, with what Alcove could not do.
func (s *Shell) statusHookSettings(c *ui.Context, pal *palette) {
	if s.statusHookFiles() == nil {
		return
	}
	t := c.Theme()
	st := &s.statusHooks
	on := s.hookPolicy("").AllOn
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, tx("终端状态钩子")).FontSize(13).Bold().Padding(0, 2)
		cardBox(c, pal, cardPlain).Children(func() {
			ui.Row(c).Key("status-hooks:all").Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, tx("自动安装并维护状态钩子")).FontSize(13.5).FontWeight(600)
					ui.Text(c, tx("在 Alcove 里打开 Gemini CLI、Qwen Code、Cursor 等终端 Agent 时，在它们的配置里写入状态钩子，用来分辨运行中、等你确认、等你输入、本轮结束和出错；被删了下次自动补上。只改 Alcove 自己写的条目，改前备份。关掉后会卸掉，不再自动补。")).
						FontSize(12).TextColor(t.TextMuted)
				})
				if st.busy {
					ui.Spinner(c).Size(12, 12).TextColor(t.TextMuted)
				}
				if toggle(c, &on).Label(tx("自动安装并维护状态钩子")).Changed() {
					s.setStatusHooks("", on)
				}
			})
			for _, program := range termsess.StatusPrograms() {
				p := s.hookPolicy(program)
				if p.Problem == "" || !p.On() {
					continue
				}
				ui.Row(c).Key("status-hooks:problem:"+program).Padding(8, 16).Gap(8).AlignItems(ui.Center).
					BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
					ui.Icon(c, icAlert).Size(12, 12).TextColor(t.Warning).Shrink(0)
					ui.Text(c, fmt.Sprintf(tx("%s 的状态钩子没装上：%s 里有不是 Alcove 写的、无法安全合并的内容（%s），Alcove 没有改动它。"),
						hookAgentTitle(program), shortHomePaths(p.File), tx(p.Problem))).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
		if st.err != "" {
			errorNote(c, st.err)
		}
	})
}

// statusHookPreference is one agent's switch, in its 启动设置.
func (s *Shell) statusHookPreference(c *ui.Context, pal *palette, program string) {
	path := termsess.StatusPath(program)
	if path == "" || s.statusHookFiles() == nil {
		return
	}
	t := c.Theme()
	p := s.hookPolicy(program)
	on := p.ProgramOn
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if toggle(c, &on).Label(tx("自动维护这个 Agent 的状态钩子")).Changed() {
			s.setStatusHooks(program, on)
		}
		ui.Text(c, tx("自动维护这个 Agent 的状态钩子")).FontSize(12).TextColor(t.TextMuted)
	})
	line := fmt.Sprintf(tx("写在 %s，改前自动备份。关掉会卸掉 Alcove 写的条目。"), shortHomePaths(path))
	if !p.AllOn {
		line = tx("所有 Agent 的状态钩子已关闭，在下方「终端状态钩子」里打开。")
	}
	ui.Text(c, line).FontSize(12).TextColor(t.TextMuted).Selectable()
	if p.Problem != "" && p.On() {
		ui.Text(c, fmt.Sprintf(tx("没装上：%s（%s）"), tx(p.Problem), shortHomePaths(p.File))).FontSize(12).TextColor(t.Warning).Selectable()
	}
}

// statusHookHint is the small note in a terminal session's header when no
// hook tells its agent's state: what it is read from instead, and how to
// have the hooks.
func (s *Shell) statusHookHint(c *ui.Context, pal *palette, tk *taskView) {
	meta := tk.meta.Terminal
	if meta == nil || tk.term == nil || !tk.term.alive() || s.isRemote() || tk.isACP() {
		return
	}
	program := meta.Program
	ok, why := termsess.CoverageOf(program, s.hookPolicy(program))
	if ok {
		return
	}
	how := tx("在 设置 › 执行者 里打开状态钩子，下次打开这个 Agent 时生效。")
	switch {
	case !termsess.Supported(program):
		how = tx("这个 CLI 还没有可用的状态钩子。")
	case s.hookPolicy(program).Problem != "":
		how = fmt.Sprintf(tx("Alcove 没有改动 %s。整理好这个文件后，下次打开会自动装上。"), shortHomePaths(s.hookPolicy(program).File))
	}
	tip := tx(why) + "。" + tx("现在靠程序自己报告的状态（OSC 7501）和终端画面来判断，可能慢一步或判断错。") + how
	t := c.Theme()
	ui.Text(c, tx("状态可能不准")).FontSize(11).FontWeight(500).TextColor(t.TextMuted).
		Background(pal.selected).Padding(1, 8).Radius(radS).Shrink(0).SingleLine().Tooltip(tip)
}

// hookStatus is what a terminal agent's hooks said last, in the words of
// every surface (status.go): an error is 出错, an ended turn 本轮结束; ""
// when they said neither.
func hookStatus(state string) (mark, string, bool) {
	switch state {
	case progstatus.Error:
		return markFail, wordFailed, true
	case progstatus.Done:
		return markDone, tx("本轮结束"), true
	}
	return markDone, "", false
}
