package shell

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
)

// Comments on a diff, sent back to the task's agent (ADR 0018 决定 4): the
// user picks lines in the diff overlay and writes a comment; comments
// gather in the overlay's 评审 list across files, and 发给 agent sends them
// all as one message, to the task's conversation, or to the plugin that
// pushed a panel task (onTaskEdit{review}). Sent ones stay, marked 已发出,
// and 可能已处理 once the lines they point at changed.

// reviewKey names the task whose diff the overlay shows.
func reviewKey(d *diffState) string {
	switch {
	case d.plugin != "":
		return app.ReviewKey("", "", d.plugin, d.panelID)
	case d.layerSession != "":
		return app.ReviewKey(d.layerWS, d.layerSession, "", "")
	case d.taskID != "":
		return app.ReviewKey(d.ws, d.taskID, "", "")
	}
	return ""
}

func (s *Shell) reviews() review.Store { return s.App.Reviews() }

// loadReview reads the task's comments once the diff is there (UI thread).
func (s *Shell) loadReview(d *diffState) {
	key := reviewKey(d)
	if key == "" {
		return
	}
	if !d.reviewLoaded {
		cs, err := s.reviews().List(key)
		if err != nil {
			d.reviewErr = tx("读不出评论：") + describe(err)
		}
		d.comments, d.reviewLoaded = cs, true
	}
	if d.browser != nil {
		d.browser.markReviews(d.comments)
	}
}

func (s *Shell) saveReview(d *diffState) {
	key, cs := reviewKey(d), append([]review.Comment(nil), d.comments...)
	go func() {
		if err := s.reviews().Save(key, cs); err != nil {
			s.post(func() { d.reviewErr = tx("保存评论失败：") + describe(err) })
		}
	}()
}

func commented(d *diffState, file string, n int) bool {
	for _, c := range d.comments {
		if c.File == file && n >= c.From && n <= c.To && !c.Sent() {
			return true
		}
	}
	return false
}

// pickLine picks line n of file: a first click a line, a second one in
// the same file the range between them, a click on a picked line drops it.
func pickLine(d *diffState, file string, n int) {
	switch {
	case d.selFile == file && d.selFrom == n && d.selTo == n:
		d.selFile, d.selFrom, d.selTo = "", 0, 0
	case d.selFile == file && d.selFrom == d.selTo && d.selFrom > 0:
		d.selFrom, d.selTo = min(d.selFrom, n), max(d.selFrom, n)
	default:
		d.selFile, d.selFrom, d.selTo = file, n, n
	}
}

// commentBox writes a comment on the picked lines, under the last of them.
func (s *Shell) commentBox(c *ui.Context, pal *palette, d *diffState) {
	if reviewKey(d) == "" {
		return
	}
	cardBox(c, pal, cardPlain).Key("comment-box").Gap(4).Padding(8).Margin(4, 0).Children(func() {
		where := d.selFile + ":" + strconv.Itoa(d.selFrom)
		if d.selTo != d.selFrom {
			where += "-" + strconv.Itoa(d.selTo)
		}
		if d.selOld {
			where += tx("（改动前）")
		}
		ui.Text(c, tx("评论 ")+where).FontSize(12).FontWeight(600)
		areaField(c, pal, &d.draft, btnM, true).Placeholder(tx("要 agent 怎么改这几行")).Label(tx("评论内容")).Lines(2, 6).AutoFocus()
		ui.Row(c).Gap(4).Children(func() {
			ui.Spacer(c)
			if button(c, btnSecondary, tx("取消")).Clicked() {
				d.clearDiffSelection()
				d.draft = ""
			}
			text := strings.TrimSpace(d.draft)
			if usableButton(c, btnPrimary, tx("添加评论"), text != "").Clicked() && text != "" {
				lines := d.browser.quote(d)
				if len(lines) == 0 {
					d.browser.selectionErr = tx("选区有折叠或截短的内容，请展开后再试，或重新选行")
					return
				}
				d.comments = append(d.comments, review.Comment{ID: newID()[:12], File: d.selFile, From: d.selFrom, To: d.selTo,
					Lines: lines, Text: text, At: time.Now().UTC()})
				d.clearDiffSelection()
				d.draft = ""
				s.saveReview(d)
			}
		})
	})
}

// reviewPanel is the overlay's 评审 list: the comments, each removable
// until sent, and 发给 agent.
func (s *Shell) reviewPanel(c *ui.Context, pal *palette, d *diffState) {
	t := c.Theme()
	if reviewKey(d) == "" || len(d.comments) == 0 && d.reviewErr == "" {
		if reviewKey(d) != "" && d.res != nil && len(d.res.Files) > 0 {
			ui.Text(c, tx("点击或拖选多行写评论，攒好后一起发给 agent。")).FontSize(12).TextColor(t.TextMuted)
		}
		return
	}
	unsent := 0
	cardBox(c, pal, cardPlain).Key("review").Gap(4).Padding(8, 12).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx("评审")).FontSize(13).FontWeight(600).Grow(1)
			for _, cm := range d.comments {
				if !cm.Sent() {
					unsent++
				}
			}
			if usableButton(c, btnPrimary, fmt.Sprintf(tx("发给 agent（%d）"), unsent), unsent > 0).Key("review-send").Clicked() && unsent > 0 {
				s.sendReview(d)
			}
		})
		for i := range d.comments {
			cm := d.comments[i]
			ui.Row(c).Key(cm.ID).Gap(8).AlignItems(ui.Start).Children(func() {
				where := cm.File + ":" + strconv.Itoa(cm.From)
				if cm.To != cm.From {
					where += "-" + strconv.Itoa(cm.To)
				}
				ui.Text(c, where).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, cm.Text).FontSize(12.5).Grow(1).MinWidth(0).Selectable()
				switch {
				case cm.Resolved:
					tag(c, pal, tx("可能已处理"))
				case cm.Sent():
					tag(c, pal, tx("已发出"))
				default:
					label := tx("删除")
					if s.danger.waiting("cm:" + cm.ID) {
						label = tx("确认删除")
					}
					if removalButton(c, label).Key("del:"+cm.ID).Clicked() && s.danger.press("cm:"+cm.ID) {
						d.comments = append(d.comments[:i:i], d.comments[i+1:]...)
						s.saveReview(d)
					}
				}
			})
		}
		if d.reviewErr != "" {
			ui.Text(c, d.reviewErr).FontSize(12).TextColor(t.Danger).Selectable()
		}
	})
}

// sendReview sends the unsent comments as one message and marks them sent
// once it went (UI thread).
func (s *Shell) sendReview(d *diffState) {
	msg := review.Message(d.comments)
	if msg == "" {
		return
	}
	d.reviewErr = ""
	mark := func() {
		now := time.Now().UTC()
		for i := range d.comments {
			if !d.comments[i].Sent() {
				d.comments[i].SentAt = now
			}
		}
		s.saveReview(d)
	}
	if d.plugin != "" {
		plugin, id := d.plugin, d.panelID
		go func() {
			err := s.App.EditPanelTask(context.Background(), plugin, id, map[string]any{"review": msg})
			s.post(func() {
				if err != nil {
					d.reviewErr = tx("没发出去：") + describe(err)
					return
				}
				mark()
			})
		}()
		return
	}
	ws, id := d.ws, d.taskID
	if d.layerSession != "" {
		ws, id = d.layerWS, d.layerSession
	}
	v := s.views[ws]
	var tk *taskView
	if v != nil {
		tk = v.tasks[id]
	}
	if tk == nil {
		d.reviewErr = tx("没发出去：") + describe(errors.New(tx("这个任务不在这台设备的任务列表里")))
		return
	}
	if err := s.sendToTask(v, tk, msg); err != nil {
		d.reviewErr = tx("没发出去：") + describe(err)
		return
	}
	mark()
}

// sendToTask sends msg to the task's agent, as its box would.
func (s *Shell) sendToTask(v *wsView, tk *taskView, msg string) error {
	if s.wakeTask(v, tk, msg) {
		return nil
	}
	if tk.isTerminal() {
		if tk.isACP() {
			if err := acpBlocked(tk); err != nil {
				return err
			}
			s.sendACP(v, tk, msg, nil)
			return nil
		}
		// Into the TUI's input as a bracketed paste (ADR 0014 决定 4).
		if tk.term == nil || tk.term.term == nil || !tk.term.sessionStarted {
			return errors.New(tx("终端会话里的程序没在跑"))
		}
		s.terminalSend(v, tk, msg)
		return nil
	}
	// Running, it queues for the next turn; idle, it starts one (send).
	s.send(v, tk, msg)
	return nil
}
