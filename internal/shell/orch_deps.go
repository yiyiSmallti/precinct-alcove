package shell

import (
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// An orchestration task's dependencies on the board: who holds it, adding
// and taking back prerequisites, the run's graph, and starting it by itself
// once they are done.

// orchStatusMark is the mark and word of a task's status, as the CLI says it.
func orchStatusMark(status string) (mark, string) {
	switch status {
	case "pending":
		return markRest, tx("等前置")
	case "ready":
		return markRest, tx("可以开始")
	case "dispatched":
		return markRun, tx("进行中")
	case "blocked":
		return markWait, tx("等决定")
	case "completed":
		return markDone, tx("已完成")
	case "failed":
		return markFail, tx("失败")
	case "cancelled":
		return markStop, tx("已取消")
	}
	return markRest, status
}

// orchDepError is what the user reads when a change was not made.
func orchDepError(err error) string {
	switch {
	case errors.Is(err, app.ErrDepCycle):
		return tx("会形成循环依赖，没有添加")
	case errors.Is(err, app.ErrDepLocked):
		return tx("任务已经开始或结束，前置不能再改")
	case errors.Is(err, app.ErrDepUnknown):
		return tx("任务不在了，刷新后再看")
	}
	return describe(err)
}

func (s *Shell) editOrchDep(task, on string, remove bool) {
	go func() {
		if err := s.App.EditOrchestrationDep(task, on, remove); err != nil {
			s.post(func() { s.notice = orchDepError(err) })
		}
	}()
}

func (s *Shell) autoStartOrch(task string) {
	go func() {
		if err := s.App.AutoStartOrchestrationTask(task); err != nil {
			s.post(func() { s.notice = orchDepError(err) })
		}
	}()
}

// orchDepLine is one task of a list: its mark, title and status.
func orchDepLine(c *ui.Context, pal *palette, d app.OrchDep, trail func()) {
	m, word := orchStatusMark(d.Status)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		stateMark(c, pal, m)
		ui.Text(c, d.Title).FontSize(12).Grow(1).MinWidth(0).SingleLine()
		ui.Text(c, word).FontSize(12).TextColor(pal.subtle).Shrink(0)
		if trail != nil {
			trail()
		}
	})
}

// orchestrationDeps is the dependencies part of an orchestration task's
// preview.
func (s *Shell) orchestrationDeps(c *ui.Context, pal *palette, task *app.PanelTask) {
	if task.Plugin != app.OrchestrationPlugin || s.isRemote() {
		return
	}
	deps, ok := s.App.OrchestrationDeps(task.ID)
	if !ok {
		return
	}
	th := c.Theme()
	ui.Column(c).Gap(8).Children(func() {
		switch {
		case len(deps.BlockedBy) > 0:
			ui.Text(c, txn("被 %d 个任务挡住", len(deps.BlockedBy))).FontSize(12.5).FontWeight(500)
		case len(deps.Prereqs) > 0:
			ui.Text(c, tx("前置都已完成")).FontSize(12.5).FontWeight(500)
		default:
			ui.Text(c, tx("没有前置任务")).FontSize(12.5).TextColor(th.TextMuted)
		}
		for _, d := range deps.Prereqs {
			orchDepLine(c, pal, d, func() {
				if deps.Editable && smallButton(c, btnGhost, tx("去掉")).Key("undep:"+task.ID+d.ID).Clicked() {
					s.editOrchDep(task.ID, d.ID, true)
				}
			})
		}
		if len(deps.Dependents) > 0 {
			ui.Text(c, txn("有 %d 个任务在等它", len(deps.Dependents))).FontSize(12).TextColor(th.TextMuted)
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			if deps.Editable && len(deps.Candidates) > 0 {
				chip := chipButton(c, pal, "adddep:"+task.ID, tx("添加前置"), false)
				chip.Children(func() {
					ui.Text(c, tx("添加前置")).FontSize(12).FontWeight(500).SingleLine()
					ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle).Shrink(0)
				})
				chip.PopoverMenuButton(func(mn *ui.Menu) {
					for _, d := range deps.Candidates {
						if d.Cycle {
							mn.Item(fmt.Sprintf(tx("%s（会形成循环）"), d.Title)).Disabled(true)
						} else if mn.Item(d.Title).Chosen() {
							s.editOrchDep(task.ID, d.ID, false)
						}
					}
				})
			}
			if deps.AutoStart && smallButton(c, btnSecondary, tx("前置完成后自动开始")).Key("autostart:"+task.ID).Clicked() {
				s.autoStartOrch(task.ID)
			}
		})
		if len(deps.Edges) > 0 {
			key := "graph:" + task.ID
			open := s.panelDetails[key]
			if disclosureButton(c, tx("依赖图"), open).Clicked() {
				s.panelDetails[key] = !open
			}
			if open {
				orchGraph(c, pal, deps, task.ID)
			}
		}
	})
}

// orchGraph draws the run's tasks by layer: each layer waits only for those
// above it. The task shown is in bold.
func orchGraph(c *ui.Context, pal *palette, deps app.OrchDeps, current string) {
	th := c.Theme()
	ui.Column(c).Gap(8).Padding(8).Radius(radM).Border(1, pal.hairline).Children(func() {
		for i, layer := range deps.Graph {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, fmt.Sprintf(tx("第 %d 步"), i+1)).FontSize(11.5).TextColor(th.TextMuted)
				for _, d := range layer {
					m, word := orchStatusMark(d.Status)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						stateMark(c, pal, m)
						title := ui.Text(c, d.Title).FontSize(12).Grow(1).MinWidth(0).SingleLine()
						if d.ID == current {
							title.FontWeight(600)
						}
						ui.Text(c, word).FontSize(12).TextColor(pal.subtle).Shrink(0)
					})
					if waits := orchWaitsFor(deps, d.ID); waits != "" {
						ui.Text(c, fmt.Sprintf(tx("等：%s"), waits)).FontSize(11.5).TextColor(pal.subtle).Padding(0, 0, 0, 16)
					}
				}
			})
		}
	})
}

// orchWaitsFor names the tasks id waits for, by title.
func orchWaitsFor(deps app.OrchDeps, id string) string {
	titles := map[string]string{}
	for _, layer := range deps.Graph {
		for _, d := range layer {
			titles[d.ID] = d.Title
		}
	}
	out := ""
	for _, e := range deps.Edges {
		if e[1] == id {
			if out != "" {
				out += tx("、")
			}
			out += titles[e[0]]
		}
	}
	return out
}
