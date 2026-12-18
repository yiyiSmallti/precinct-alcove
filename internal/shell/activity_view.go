package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/activity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// 新完成, beside 待处理 on 看板: a line for each turn of a task that ended
// (done, failed or stopped), newest first, until the user clears it. A
// line is unread by the task's own Unread flag, the sidebar's 有新消息 and
// the menu's 标记为未读: the newest line of a task that has news is the
// news, and opening the task, or reading the line here, reads it
// everywhere (internal/core/activity).

// PageActivity is 看板's 新完成 view.
const PageActivity = "activity"

type activityState struct {
	doneFeed doneFeed
}

// doneFeed is the feed as the window holds it; the store on disk follows.
type doneFeed struct {
	list []activity.Entry
}

// loadFeed reads the feed, and has the window read it again when another
// device reads or clears a line.
func (s *Shell) loadFeed() {
	s.App.SetActivityHandler(s.reloadFeed)
	s.reloadFeed()
}

// reloadFeed reads the feed and the read state of its tasks from disk.
func (s *Shell) reloadFeed() {
	a := s.App
	go func() {
		list, err := a.Activity().List()
		if err != nil {
			s.post(func() { s.notice = tx("读取新完成失败：") + describe(err) })
			return
		}
		unread := map[[2]string]bool{}
		for _, e := range list {
			if ts, err := a.Tasks.List(e.Workspace); err == nil {
				for _, t := range ts {
					unread[[2]string{e.Workspace, t.ID}] = t.Unread
				}
			}
		}
		s.post(func() {
			s.doneFeed.list = list
			for ws, idx := range s.index {
				for i := range idx {
					if u, ok := unread[[2]string{ws, idx[i].ID}]; ok {
						idx[i].Unread = u
						if v := s.views[ws]; v != nil {
							if tk := v.tasks[idx[i].ID]; tk != nil {
								tk.meta.Unread = u
							}
						}
					}
				}
			}
		})
	}()
}

// saveFeed writes the feed as the window holds it, and tells the phones.
func (s *Shell) saveFeed() {
	if s.App == nil {
		return
	}
	a, list := s.App, append([]activity.Entry(nil), s.doneFeed.list...)
	s.saves.background("activity", s.saves.next(), func() {
		if err := a.Activity().Save(list); err != nil {
			s.post(func() { s.notice = tx("无法保存新完成：") + describe(err) })
			return
		}
		a.ActivityChanged(false)
	})
}

// noteTurnEnded adds the turn of t that just ended to the feed.
func (s *Shell) noteTurnEnded(v *wsView, t *taskView) {
	outcome := activity.Done
	switch short := endedShort(t.session); {
	case t.err != "" || short != nil && short.IsError:
		outcome = activity.Failed
	case short != nil:
		outcome = activity.Stopped
	}
	e := activity.Entry{
		ID:        activity.NewID(),
		Workspace: v.ws.ID,
		Task:      t.meta.ID,
		Title:     taskTitle(t),
		Who:       s.taskWho(t),
		Outcome:   outcome,
		Preview:   activity.Preview(lastReply(t.session.Entries)),
		At:        s.nowT().UTC(),
	}
	if e.Preview == "" && outcome == activity.Failed {
		e.Preview = activity.Preview(t.err)
	}
	s.doneFeed.list = activity.Prepend(s.doneFeed.list, e)
	s.saveFeed()
}

// noteTerminalTurn is noteTurnEnded for a terminal session (a CLI in a
// terminal, or over ACP): its turn ends by the program's hooks or status
// reports, not by a runtime's events. A turn that ended out of the user's
// sight is news in the sidebar too, as for any task. Terminal callbacks
// run under withLocalState, so the views are this computer's even while the
// window shows another device.
func (s *Shell) noteTerminalTurn(tk *taskView) {
	v, owner := s.alertTask(tk.meta.ID)
	if v == nil || owner != tk || s.App == nil {
		return
	}
	if s.page != pageWS+v.ws.ID || v.current != tk.meta.ID {
		s.setTaskUnread(v, tk, true)
	}
	s.noteTurnEnded(v, tk)
}

// lastReply is the text of the last turn's last reply, "" when it wrote
// none.
func lastReply(es []*events.Entry) string {
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case events.Assistant:
			if strings.TrimSpace(es[i].Text) != "" {
				return es[i].Text
			}
		case events.User:
			return ""
		}
	}
	return ""
}

// feedTask is the task a line is about, as the window knows it now; false
// once the task is gone.
func (s *Shell) feedTask(ws, id string) (tasks.Task, bool) {
	if v := s.views[ws]; v != nil {
		if tk := v.tasks[id]; tk != nil {
			return tk.meta, true
		}
	}
	for _, t := range s.index[ws] {
		if t.ID == id {
			return t, true
		}
	}
	return tasks.Task{}, false
}

// feedItem is a line of the feed with its read state.
type feedItem struct {
	activity.Entry
	unread bool
}

// feedItems is the feed the page lists: the lines of tasks still there,
// each with its read state.
func (s *Shell) feedItems() []feedItem {
	var list []activity.Entry
	for _, e := range s.doneFeed.list {
		if _, ok := s.feedTask(e.Workspace, e.Task); ok {
			list = append(list, e)
		}
	}
	unread := activity.Unread(list, func(ws, id string) bool {
		t, _ := s.feedTask(ws, id)
		return t.Unread
	})
	out := make([]feedItem, len(list))
	for i, e := range list {
		out[i] = feedItem{e, unread[i]}
	}
	return out
}

// feedUnread is the count on 新完成's tab.
func (s *Shell) feedUnread() int {
	n := 0
	for _, it := range s.feedItems() {
		if it.unread {
			n++
		}
	}
	return n
}

// readFeedTask marks a task read, as opening it does.
func (s *Shell) readFeedTask(ws, id string) {
	if v := s.view(ws); v != nil {
		if tk := v.tasks[id]; tk != nil && tk.meta.Unread {
			s.setTaskUnread(v, tk, false)
		}
	}
}

// readAllFeed marks every task with an unread line read.
func (s *Shell) readAllFeed() {
	for _, it := range s.feedItems() {
		if it.unread {
			s.readFeedTask(it.Workspace, it.Task)
		}
	}
}

// clearFeed clears one line. A line that was its task's news is read too,
// so no older turn of the task becomes the news instead.
func (s *Shell) clearFeed(it feedItem) {
	if it.unread {
		s.readFeedTask(it.Workspace, it.Task)
	}
	s.dropFeed(func(e activity.Entry) bool { return e.ID == it.ID })
}

// clearReadFeed clears every line already read.
func (s *Shell) clearReadFeed() {
	unread := map[string]bool{}
	for _, it := range s.feedItems() {
		if it.unread {
			unread[it.ID] = true
		}
	}
	s.dropFeed(func(e activity.Entry) bool { return !unread[e.ID] })
}

func (s *Shell) dropFeed(drop func(activity.Entry) bool) {
	out := make([]activity.Entry, 0, len(s.doneFeed.list))
	for _, e := range s.doneFeed.list {
		if !drop(e) {
			out = append(out, e)
		}
	}
	s.doneFeed.list = out
	s.saveFeed()
}

// openFeed opens the task a line is about, which reads it.
func (s *Shell) openFeed(it feedItem) {
	v := s.view(it.Workspace)
	if v == nil || v.tasks[it.Task] == nil {
		s.notice = tx("找不到这个任务，可能已被移除")
		return
	}
	s.openTask(v, it.Task)
}

// feedOutcome is how a turn ended, as a mark and its word.
func feedOutcome(outcome string) (mark, string) {
	switch outcome {
	case activity.Failed:
		return markFail, wordFailed
	case activity.Stopped:
		return markStop, wordStopped
	}
	return markDone, wordDone
}

// activityTab is 新完成's choice on 看板's tabs, with its unread count.
func (s *Shell) activityTab(c *ui.Context, pal *palette) {
	text := tx("新完成")
	if n := s.feedUnread(); n > 0 {
		text = fmt.Sprintf(tx("新完成 %d"), n)
	}
	if viewTab(c, pal, "board:activity", text, s.page == PageActivity) {
		s.page = PageActivity
	}
}

// activityView is 看板's 新完成 view.
func (s *Shell) activityView(c *ui.Context, pal *palette) {
	items := s.feedItems()
	unread := 0
	for _, it := range items {
		if it.unread {
			unread++
		}
	}
	pageHeader(c, pal, head{mark: func() { headIcon(c, icBoard) }, title: tx("看板"), actions: func() {
		if unread > 0 && button(c, btnSecondary, tx("全部已读")).Clicked() {
			s.readAllFeed()
		}
		if len(items) > unread && button(c, btnSecondary, tx("清除已读")).Clicked() {
			s.clearReadFeed()
		}
	}})
	s.boardBar(c, pal, nil)
	if len(items) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icCheck, pal.done, tx("还没有新完成的任务"), tx("任务每结束一轮，都会在这里记一条。"), nil)
		})
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(0, boardPad, 32).Children(func() {
			for _, d := range feedDays(items, s.nowT()) {
				splitSection(c, pal, "feed:"+d.title, d.title, len(d.items), func() {
					for i, it := range d.items {
						s.activityRow(c, pal, it, i == 0)
					}
				})
			}
		})
	})
}

// feedDay is the lines of one day, or of every day before yesterday.
type feedDay struct {
	title string
	items []feedItem
}

// feedDays parts the feed by day, in the order it came: newest first.
func feedDays(items []feedItem, now time.Time) []feedDay {
	today := startOfDay(now.Local())
	var out []feedDay
	for _, it := range items {
		title := tx("更早")
		switch at := it.At.Local(); {
		case !at.Before(today):
			title = tx("今天")
		case !at.Before(today.AddDate(0, 0, -1)):
			title = tx("昨天")
		}
		if n := len(out); n == 0 || out[n-1].title != title {
			out = append(out, feedDay{title: title})
		}
		d := &out[len(out)-1]
		d.items = append(d.items, it)
	}
	return out
}

// activityRow is one ended turn: whose task, who carried it out, how it
// ended and when, and the head of its last reply. A click opens the task.
func (s *Shell) activityRow(c *ui.Context, pal *palette, it feedItem, first bool) {
	t := c.Theme()
	m, word := feedOutcome(it.Outcome)
	where := ""
	if w := s.find(it.Workspace); w != nil {
		where = s.wsName(*w)
	}
	acted := false
	box := lineRow(c, pal, "feed:"+it.ID, first).Padding(8).AlignItems(ui.Start).
		Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("打开 %s"), it.Title))
	box.Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
			// The dot holds its room when read, so the lines stay aligned.
			dot := ui.Box(c).Size(8, 8).Margin(8, 0, 0).Radius(radS).Shrink(0)
			if it.unread {
				dot.Background(pal.running).Label(tx("未读")).Tooltip(tx("未读"))
			}
			if v := s.views[it.Workspace]; v != nil {
				if tk := v.tasks[it.Task]; tk != nil {
					s.taskFace(tk)(c, 24)
				}
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					title := ui.Text(c, it.Title).FontSize(13).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if it.unread {
						title.FontWeight(600)
					}
					statusTag(c, pal, m, word)
					ui.Spacer(c)
					ui.Text(c, when(it.At)).FontSize(11).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0).Tooltip(it.At.Local().Format("2006-01-02 15:04"))
				})
				meta := strings.TrimPrefix(where+" · "+it.Who, " · ")
				meta = strings.TrimSuffix(meta, " · ")
				if meta != "" {
					ui.Text(c, meta).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…")
				}
				if it.Preview != "" {
					ui.Text(c, it.Preview).FontSize(12).TextColor(t.TextMuted)
				}
			})
		})
		ui.Row(c).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
			if it.unread && smallButton(c, btnGhost, tx("标为已读")).Clicked() {
				acted = true
				s.readFeedTask(it.Workspace, it.Task)
			}
			if smallButton(c, btnGhost, tx("清除")).Clicked() {
				acted = true
				s.clearFeed(it)
			}
		})
	})
	if !acted && box.Clicked() {
		s.openFeed(it)
	}
}
