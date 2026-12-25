package shell

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// cardCheckUI is the inline return form of a card waiting on its owner.
type cardCheckUI struct {
	returnFor   string
	returnText  string
	returnErr   string
	focusReturn bool
}

// checkerName names who accepts a card: Index by her current name, or a
// bot's contact name, falling back to its id.
func (s *Shell) checkerName(checker string) string {
	if checker == "index" {
		return idxName(s, s.indexContact())
	}
	if checker == "me" {
		return tx("你") // a card whose checker's own work ended
	}
	if id, ok := strings.CutPrefix(checker, "bot:"); ok {
		for _, ct := range s.bots.contacts {
			if ct.ID == id && ct.Name != "" {
				return ct.Name
			}
		}
		return id
	}
	return checker
}

// checkVerdictLabel is a check verdict in the window's words.
func checkVerdictLabel(verdict string) string {
	switch verdict {
	case board.CheckPass:
		return tx("合格")
	case board.CheckReturn:
		return tx("退回")
	case board.CheckAsk:
		return tx("交给你")
	}
	return verdict
}

// cardNeedTitles names the cards a card waits for, never their ids.
func (s *Shell) cardNeedTitles(needs []string) []string {
	titles := map[string]string{}
	for _, it := range s.bots.board {
		if it.Title != "" {
			titles[it.ID] = it.Title
		}
	}
	out := make([]string, 0, len(needs))
	for _, id := range needs {
		title := titles[id]
		if title == "" && s.App != nil {
			for _, st := range []*board.Store{s.App.Board, s.App.OrgBoard} {
				if st == nil {
					continue
				}
				if c, err := st.Get(id); err == nil && c.Title != "" {
					title = c.Title
					break
				}
			}
		}
		if title == "" {
			title = id
		}
		out = append(out, title)
	}
	return out
}

// cardNote is a card's latest note with dependency ids replaced by titles.
func (s *Shell) cardNote(it app.BoardItem) string {
	note := cardNote(it)
	if strings.HasPrefix(it.Note, "等待依赖：") && len(it.Needs) > 0 {
		if titles := s.cardNeedTitles(it.Needs); len(titles) > 0 {
			return tx("等待依赖：") + strings.Join(titles, "、")
		}
	}
	return note
}

// cardCheckDetails shows the owner's words, acceptance records, executor
// and the cards the card waits for.
func (s *Shell) cardCheckDetails(c *ui.Context, pal *palette, it app.BoardItem) {
	if it.Executor != "" {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("执行者")).FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Text(c, s.panelExecutorLabel(it.Executor)).FontSize(12.5).Selectable()
		})
	}
	if it.UserWords != "" {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, tx("用户原话")).FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Text(c, it.UserWords).FontSize(13).Selectable()
		})
	}
	if len(it.Needs) > 0 {
		titles := s.cardNeedTitles(it.Needs)
		ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, tx("在等：")).FontSize(12).TextColor(c.Theme().TextMuted).Shrink(0)
			ui.Text(c, strings.Join(titles, "、")).FontSize(12.5).Selectable()
		})
	}
	if len(it.Checks) > 0 {
		ui.Text(c, tx("验收记录")).FontSize(12).FontWeight(600).TextColor(c.Theme().TextMuted)
		for _, ck := range it.Checks {
			who := s.checkerName(ck.By)
			if ck.By == "timeout" {
				who = tx("超时")
			} else if ck.By == "me" || ck.By == "owner" {
				who = tx("我")
			}
			reason := ck.Note
			if reason == "" {
				reason = "—"
			}
			at := ck.At.Local().Format("01-02 15:04")
			ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				for _, part := range []string{who, checkVerdictLabel(ck.Verdict), reason, at} {
					if part != who {
						ui.Text(c, "·").FontSize(12).TextColor(c.Theme().TextMuted).Shrink(0)
					}
					ui.Text(c, part).FontSize(12.5).Selectable()
				}
			})
		}
	}
}

// cardActionDo runs an owner action on a card and reloads the board.
func (s *Shell) cardActionDo(req mesh.CardUpdateRequest) {
	go func() {
		_, err := s.App.CardAction(context.Background(), req)
		s.post(func() {
			if err != nil {
				s.notice = tx("操作失败 · ") + describe(err)
				return
			}
			s.loadContacts()
		})
	}()
}

// cardCheckActions offers 算完成 and 退回重做 (with a required reason) on
// a card with a checker that waits on its owner.
func (s *Shell) cardCheckActions(c *ui.Context, pal *palette, it app.BoardItem) {
	if it.Checker == "" || it.State != board.Waiting || it.Review || it.Project != nil || !it.CheckAsked {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		if s.cardCheck.returnFor == it.ID {
			field := areaField(c, pal, &s.cardCheck.returnText, btnM, true).Lines(2, 4).Label(tx("退回原因")).Placeholder(tx("要改什么")).Grow(1).MinWidth(160)
			if s.cardCheck.focusReturn {
				field.Focus()
				s.cardCheck.focusReturn = false
			}
			if s.cardCheck.returnErr != "" {
				ui.Text(c, s.cardCheck.returnErr).FontSize(12).TextColor(c.Theme().Danger)
			}
			if smallButton(c, btnPrimary, tx("退回重做")).Clicked() {
				text := strings.TrimSpace(s.cardCheck.returnText)
				if text == "" {
					s.cardCheck.returnErr = tx("退回必须写明原因")
					s.cardCheck.focusReturn = true
					return
				}
				s.cardCheck.returnFor, s.cardCheck.returnText, s.cardCheck.returnErr = "", "", ""
				s.cardActionDo(mesh.CardUpdateRequest{ID: it.ID, Action: "answer", Text: text})
			}
			if smallButton(c, btnGhost, tx("取消")).Clicked() {
				s.cardCheck.returnFor, s.cardCheck.returnText, s.cardCheck.returnErr = "", "", ""
			}
			return
		}
		if smallButton(c, btnPrimary, tx("算完成")).Clicked() {
			s.cardActionDo(mesh.CardUpdateRequest{ID: it.ID, Action: "done"})
		}
		if smallButton(c, btnSecondary, tx("退回重做")).Clicked() {
			s.cardCheck.returnFor, s.cardCheck.returnText, s.cardCheck.returnErr = it.ID, "", ""
			s.cardCheck.focusReturn = true
		}
	})
}
