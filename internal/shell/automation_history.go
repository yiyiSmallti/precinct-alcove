package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
)

type autoHistory struct {
	bot, id, next string
	cursors       []string
	rows          []app.AutoRun
	loading, busy bool
	confirm       dangerConfirm
}

func (s *Shell) toggleAutoHistory(at app.Automation) {
	if h := s.autos.history; h != nil && h.id == at.ID && h.bot == at.Bot {
		s.autos.history = nil
		return
	}
	s.autos.history = &autoHistory{bot: at.Bot, id: at.ID, cursors: []string{""}}
	s.reloadAutoHistory()
}

func (s *Shell) reloadAutoHistory() {
	h := s.autos.history
	if h == nil || h.loading {
		return
	}
	cursor := h.cursors[len(h.cursors)-1]
	h.loading = true
	go func() {
		rows, next := s.App.AutomationHistory(h.bot, h.id, cursor, 10)
		s.post(func() { h.loading = false; h.rows, h.next = rows, next })
	}()
}

func (s *Shell) autoRunDetails(c *ui.Context, pal *palette, at app.Automation) {
	if at.Problem != "" {
		ui.Text(c, at.Problem).Padding(4, 12).FontSize(12).TextColor(c.Theme().Danger).Selectable()
	}
	if at.Check.LiveProblem != "" {
		ui.Text(c, at.Check.LiveProblem).Padding(4, 12).FontSize(12).TextColor(pal.subtle).Selectable()
	}
	if at.HookURL != "" {
		ui.Text(c, at.HookURL).Padding(4, 12).FontSize(12).TextColor(pal.subtle).Selectable()
	}
	h := s.autos.history
	if h == nil || h.bot != at.Bot || h.id != at.ID {
		return
	}
	ui.Column(c).Key("runs:"+at.ID).Gap(8).Padding(8, 12).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("运行历史 · 第 %d 页"), len(h.cursors))).FontSize(12).FontWeight(600).Grow(1)
			if len(h.cursors) > 1 && smallButton(c, btnGhost, tx("上一页")).Clicked() && !h.loading {
				h.cursors = h.cursors[:len(h.cursors)-1]
				s.reloadAutoHistory()
			}
			if h.next != "" && smallButton(c, btnSecondary, tx("下一页")).Clicked() && !h.loading {
				h.cursors = append(h.cursors, h.next)
				s.reloadAutoHistory()
			}
			if smallButton(c, btnGhost, tx("收起")).Clicked() {
				s.autos.history = nil
			}
		})
		if len(h.rows) == 0 && !h.loading {
			ui.Text(c, tx("还没有运行记录")).FontSize(12).TextColor(pal.subtle)
		}
		for _, r := range h.rows {
			ui.Row(c).Key("run:" + r.CardID).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				state := panelStateWord(r.State)
				done := board.Terminal(r.State) || strings.HasPrefix(r.State, "skipped_")
				switch r.State {
				case "skipped_precheck":
					state = tx("检查跳过")
				case "skipped_grace":
					state = tx("错过")
				case board.Cancelled:
					state = tx("已取消")
				case board.Planning:
					state = tx("准备中")
				}
				ui.Text(c, r.At.Local().Format("01-02 15:04:05")+" · "+state).FontSize(12)
				if r.Duration > 0 {
					ui.Text(c, r.Duration.Round(time.Second).String()).FontSize(12).TextColor(pal.subtle)
				}
				if r.Tokens > 0 {
					ui.Text(c, fmt.Sprintf("%d tokens", r.Tokens)).FontSize(12).TextColor(pal.subtle)
				}
				ui.Spacer(c)
				if v := s.view(at.Workspace); r.Session != "" && v != nil && v.tasks[r.Session] != nil {
					if smallButton(c, btnGhost, tx("打开会话")).Clicked() {
						s.openTask(v, r.Session)
					}
				}
				label := tx("重跑")
				if !done {
					label = tx("取消运行")
					if h.confirm.waiting(r.CardID) {
						label = tx("确认取消")
					}
				}
				if smallButton(c, btnSecondary, label).Clicked() && !h.busy && (done || h.confirm.press(r.CardID)) {
					h.busy = true
					go func() {
						err := s.App.AutomationAction(context.Background(), at.Bot, at.ID, r.CardID, done)
						s.post(func() {
							h.busy = false
							if err != nil {
								s.autos.err = describe(err)
							} else {
								s.autos.err = ""
							}
							h.cursors = []string{""}
							s.loadAutomations()
						})
					}()
				}
			})
			if r.Remark != "" {
				ui.Text(c, tx(r.Remark)).FontSize(12).MaxLines(3).TextColor(pal.subtle).Selectable().Tooltip(tx(r.Remark))
			}
		}
	})
}
