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
	line := func(text string, ink ui.Color) {
		if text != "" {
			ui.Text(c, text).Padding(0, 8, 8).FontSize(12).TextColor(ink).Selectable()
		}
	}
	line(at.Problem, c.Theme().Danger)
	line(at.Check.LiveProblem, pal.subtle)
	line(at.HookURL, pal.subtle)
	h := s.autos.history
	if h == nil || h.bot != at.Bot || h.id != at.ID {
		return
	}
	ui.Column(c).Key("runs:"+at.Bot+"/"+at.ID).Padding(4, 0, 12, 16).Children(func() {
		ui.Row(c).MinHeight(pal.boardRowH).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("运行历史 · 第 %d 页"), len(h.cursors))).FontSize(12).FontWeight(600).Grow(1)
			if len(h.cursors) > 1 && smallButton(c, btnGhost, tx("上一页")).Clicked() && !h.loading {
				h.cursors = h.cursors[:len(h.cursors)-1]
				s.reloadAutoHistory()
			}
			if h.next != "" && smallButton(c, btnGhost, tx("下一页")).Clicked() && !h.loading {
				h.cursors = append(h.cursors, h.next)
				s.reloadAutoHistory()
			}
			if smallButton(c, btnGhost, tx("收起")).Clicked() {
				s.autos.history = nil
			}
		})
		if len(h.rows) == 0 && !h.loading {
			ui.Text(c, tx("还没有运行记录")).Padding(0, 8).FontSize(12).TextColor(pal.subtle)
		}
		for _, r := range h.rows {
			s.autoRunRow(c, pal, at, h, r)
		}
	})
}

// autoRunRow is one run of the history: when, how it went, what it took, and
// what can be done with it.
func (s *Shell) autoRunRow(c *ui.Context, pal *palette, at app.Automation, h *autoHistory, r app.AutoRun) {
	t := c.Theme()
	lineRow(c, pal, "run:"+r.CardID, false).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, r.At.Local().Format("01-02 15:04:05")).FontSize(12).FontFeatures("tnum")
				ink := t.TextMuted
				if r.State == board.Failed {
					ink = t.Danger
				}
				ui.Text(c, autoStateWord(r.State)).FontSize(12).TextColor(ink)
				if r.Duration > 0 {
					ui.Text(c, r.Duration.Round(time.Second).String()).FontSize(12).TextColor(pal.subtle)
				}
				if r.Tokens > 0 {
					ui.Text(c, fmt.Sprintf("%d tokens", r.Tokens)).FontSize(12).TextColor(pal.subtle)
				}
			})
			if r.Remark != "" {
				ui.Text(c, tx(r.Remark)).FontSize(12).MaxLines(3).TextColor(pal.subtle).Selectable().Tooltip(tx(r.Remark))
			}
		})
		if v := s.view(at.Workspace); r.Session != "" && v != nil && v.tasks[r.Session] != nil {
			if smallButton(c, btnGhost, tx("打开会话")).Shrink(0).Clicked() {
				s.openTask(v, r.Session)
			}
		}
		done := board.Terminal(r.State) || strings.HasPrefix(r.State, "skipped_")
		label := tx("重跑")
		if !done {
			label = tx("取消运行")
			if h.confirm.waiting(r.CardID) {
				label = tx("确认取消")
			}
		}
		if smallButton(c, btnSecondary, label).Shrink(0).Clicked() && !h.busy && (done || h.confirm.press(r.CardID)) {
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
}

// autoStateWord is how a run went, in words.
func autoStateWord(state string) string {
	switch state {
	case "skipped_precheck":
		return tx("检查跳过")
	case "skipped_grace":
		return tx("错过")
	case board.Cancelled:
		return tx("已取消")
	case board.Planning:
		return tx("准备中")
	}
	return panelStateWord(state)
}
