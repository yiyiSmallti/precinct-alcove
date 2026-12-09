package shell

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// How often the side panel reads the session's pull request again: soon
// while its checks run, seldom once it is merged or closed.
const (
	prEveryPending = 20 * time.Second
	prEveryOpen    = time.Minute
	prEveryNone    = time.Minute
	prEveryDone    = 10 * time.Minute
)

// refreshPR reads the pull request of the session's branch in the
// background, and links the session to it the first time it is found: the
// session then keeps it once the branch is merged and gone.
func (s *Shell) refreshPR(v *wsView, tk *taskView) {
	ts := tk.term
	every := ts.prEvery
	if every == 0 {
		every = prEveryNone
	}
	if ts.prBusy || (!ts.prAt.IsZero() && time.Since(ts.prAt) < every) || ts.dir == "" {
		return
	}
	ts.prBusy = true
	ws, dir, known := v.ws.ID, ts.dir, ""
	if p := tk.meta.PullRequest; p != nil {
		known = p.URL
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		pr, err := s.App.SessionPullRequest(ctx, ws, dir, known)
		cancel()
		s.post(func() {
			ts.prBusy, ts.prAt = false, time.Now()
			if err != nil {
				ts.prErr, ts.prEvery = describe(err), prEveryOpen
				return
			}
			ts.pr, ts.prErr = pr, ""
			switch {
			case pr == nil:
				ts.prEvery = prEveryNone
			case pr.State != "open":
				ts.prEvery = prEveryDone
			case pr.ChecksState() == "pending":
				ts.prEvery = prEveryPending
			default:
				ts.prEvery = prEveryOpen
			}
			// A session removed meanwhile is not saved again: that would
			// bring it back past its removal.
			if pr != nil && pr.URL != "" && v.tasks[tk.meta.ID] == tk && (tk.meta.PullRequest == nil || tk.meta.PullRequest.URL != pr.URL) {
				tk.meta.PullRequest = &tasks.PullRequest{URL: pr.URL, Number: pr.Number}
				s.saveTask(v, tk)
			}
		})
	}()
}

// prStateWord is a pull request's state as the panel words it, and its mark.
func prStateWord(pr *forge.PR) (mark, string) {
	switch {
	case pr.State == "merged":
		return markDone, "已合并"
	case pr.State == "closed":
		return markRest, "已关闭"
	case pr.Draft:
		return markRest, "草稿"
	case pr.Mergeable == "conflicting":
		return markFail, "有冲突"
	case pr.Review == "changes_requested":
		return markWait, "要求修改"
	case pr.ChecksState() == "failure":
		return markFail, "检查未通过"
	case pr.ChecksState() == "pending":
		return markRun, "检查中"
	case pr.Review == "approved":
		return markDone, "已批准，可合并"
	case pr.Mergeable == "mergeable":
		return markDone, "可以合并"
	}
	return markRun, "待评审"
}

func checkMark(state string) mark {
	switch state {
	case "success":
		return markDone
	case "failure":
		return markFail
	case "skipped":
		return markRest
	}
	return markRun
}

// prCard is the side panel's 拉取请求: the session's pull request, whether
// it merges, its checks and its comments; nothing while the session's
// branch has none.
func (s *Shell) prCard(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	ts := tk.term
	s.refreshPR(v, tk)
	pr := ts.pr
	if pr == nil && ts.prErr == "" {
		return
	}
	t := c.Theme()
	title := "拉取请求"
	if pr != nil && pr.Number > 0 {
		title = fmt.Sprintf("拉取请求 #%d", pr.Number)
	}
	cardHead(c, pal, icBranch, title, func() {
		if iconButton(c, pal, icReload, "刷新拉取请求", false).Size(26, 26).Clicked() && !ts.prBusy {
			ts.prAt = time.Time{}
		}
		if pr != nil && pr.URL != "" && iconButton(c, pal, icOpen, "在浏览器打开", false).Size(26, 26).Clicked() {
			go openURL(pr.URL)
		}
	})
	ui.Column(c).Key("pr-card").MaxHeight(320).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Padding(10, 14, 12).Gap(10).Children(func() {
				if ts.prErr != "" {
					ui.Text(c, "读取失败："+ts.prErr).FontSize(12).TextColor(t.Danger).LineHeight(1.45).Selectable()
				}
				if pr == nil {
					return
				}
				ui.Text(c, pr.Title).FontSize(13).FontWeight(600).LineHeight(1.4).MaxLines(2).Ellipsis("…").Selectable()
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					m, word := prStateWord(pr)
					statusPill(c, pal, m, word)
					where := pr.Branch
					if pr.Base != "" {
						where += " → " + pr.Base
					}
					ui.Text(c, where).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
				switch {
				case pr.State == "merged" && !pr.MergedAt.IsZero():
					ui.Text(c, "合并于 "+when(pr.MergedAt)).FontSize(12).TextColor(t.TextMuted)
				case pr.State == "closed" && !pr.ClosedAt.IsZero():
					ui.Text(c, "关闭于 "+when(pr.ClosedAt)+"，没有合并").FontSize(12).TextColor(t.TextMuted)
				}
				if len(pr.Checks) > 0 {
					ui.Text(c, fmt.Sprintf("检查 %d/%d 通过", pr.Passed(), len(pr.Checks))).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
					ui.Column(c).Gap(2).Children(func() {
						for i, ck := range pr.Checks {
							r := ui.Row(c).Key(fmt.Sprintf("check:%d", i)).Height(24).Gap(8).Padding(0, 6).AlignItems(ui.Center).Radius(6).Label(ck.Name)
							if ck.URL != "" {
								r.Cursor(ui.CursorPointer).Focusable().Tooltip(ck.URL)
								if r.Hovered() {
									r.Background(pal.hover)
								}
							}
							r.Children(func() {
								stateMark(c, pal, checkMark(ck.State))
								ui.Text(c, ck.Name).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							})
							if ck.URL != "" && r.Clicked() {
								go openURL(ck.URL)
							}
						}
					})
				}
				ui.Text(c, fmt.Sprintf("评论（%d）", len(pr.Comments))).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
				if len(pr.Comments) == 0 {
					ui.Text(c, "还没有评论").FontSize(12).TextColor(pal.subtle)
				}
				for _, cm := range pr.Comments {
					ui.Column(c).Key("comment:"+cm.ID).Gap(3).Padding(7, 9).Radius(8).Background(pal.selected).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, cm.Author).FontSize(12).FontWeight(600).SingleLine().Shrink(0)
							switch cm.Review {
							case "approved":
								ui.Text(c, "批准").FontSize(10.5).Bold().TextColor(pal.done).Background(pal.done.Alpha(0.12)).Padding(1, 5).Radius(4).Shrink(0)
							case "changes_requested":
								ui.Text(c, "要求修改").FontSize(10.5).Bold().TextColor(pal.waiting).Background(pal.waiting.Alpha(0.14)).Padding(1, 5).Radius(4).Shrink(0)
							}
							if cm.Path != "" {
								ui.Text(c, cm.Path).FontSize(11).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							}
							ui.Spacer(c)
							if !cm.At.IsZero() {
								ui.Text(c, when(cm.At)).FontSize(11).TextColor(pal.subtle).Shrink(0)
							}
						})
						if cm.Body != "" {
							ui.Text(c, clip(cm.Body, 1200)).FontSize(12).LineHeight(1.45).MaxLines(6).Ellipsis("…").Selectable()
						}
					})
				}
			})
		})
	})
}
