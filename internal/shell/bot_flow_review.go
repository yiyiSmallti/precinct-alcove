package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// flowReview is a work card's review of its organisation pull request in
// the bot's conversation, so the owner does not leave Alcove for Gitea
// (2026-12-21): 看改动 opens the pull request's diff in the page's pane
// beside the conversation (flowDetailPane), 合并
// merges it with the owner's Gitea account after a second click, 要求修改
// sends what to change back to the bot. The 连廊 plugin does each
// (App.OrgCodeReview).
type flowReview struct {
	// stamp is the card's UpdatedAt this review is of: a card that moved
	// (a new round in review) starts over, its old diff and result gone.
	stamp time.Time
	busy  string // the action under way: diff, merge or changes
	err   string
	// done says what the last merge or request for changes did; the card
	// takes no more review until it moves.
	done string

	// diffErr is why the diff could not be read, said in the pane.
	diffErr   string
	loaded    bool
	files     []worktree.FileDiff
	truncated bool
	open      map[string]bool // files and gaps opened in the diff

	confirm bool // 合并 clicked once: 确认合并 or 取消
	asking  bool // the 要求修改 box is open
	text    string
}

// flowReviewOf is card id's review state, started over when the card moved.
func (ch *botChat) flowReviewOf(it *app.BoardItem) *flowReview {
	if ch.flowReviews == nil {
		ch.flowReviews = map[string]*flowReview{}
	}
	r := ch.flowReviews[it.ID]
	if r == nil {
		r = &flowReview{stamp: it.UpdatedAt, open: map[string]bool{}}
		ch.flowReviews[it.ID] = r
	}
	if !r.stamp.Equal(it.UpdatedAt) && r.busy == "" {
		*r = flowReview{stamp: it.UpdatedAt, open: map[string]bool{}}
	}
	return r
}

// flowReviewButtons are the review's ways on the card's row of buttons.
func (s *Shell) flowReviewButtons(c *ui.Context, ch *botChat, it *app.BoardItem, r *flowReview) {
	if r.done == "" {
		idle := r.busy == ""
		if r.confirm {
			if smallUsableButton(c, btnPrimary, tx("确认合并"), idle).Key("flow-merge-yes").Clicked() && idle {
				s.flowReviewDo(ch, it, r, app.OrgReviewMerge)
			}
			if smallUsableButton(c, btnSecondary, tx("取消"), idle).Key("flow-merge-no").Clicked() && idle {
				r.confirm = false
			}
		} else {
			if smallUsableButton(c, btnPrimary, tx("合并"), idle).Key("flow-merge").Clicked() && idle {
				r.confirm, r.asking, r.err = true, false, ""
			}
			if smallUsableButton(c, btnSecondary, tx("要求修改"), idle).Key("flow-changes").Clicked() && idle {
				r.asking, r.err = !r.asking, ""
			}
		}
	}
	label := tx("看改动")
	if ch.showing(it.ID, flowDetailDiff) {
		label = tx("收起改动")
	}
	if smallButton(c, btnSecondary, label).Key("flow-diff").Clicked() {
		s.toggleFlowDetail(c, ch, it, flowDetailDiff, "")
	}
}

// flowReviewBody is what the review puts under the card's buttons: why an
// action failed, what it did, the merge's question, the box for the
// changes. The diff is in the pane.
func (s *Shell) flowReviewBody(c *ui.Context, pal *palette, ch *botChat, ct app.Contact, it *app.BoardItem, r *flowReview) {
	t := c.Theme()
	if r.err != "" {
		ui.Text(c, r.err).FontSize(12).TextColor(t.Danger).MaxLines(4).Ellipsis("…")
	}
	if r.done != "" {
		ui.Text(c, r.done).FontSize(12.5).TextColor(t.TextMuted)
	}
	switch {
	case r.done != "":
	case r.confirm:
		what := tx("用你自己的账号合并这个 PR，合并后连廊把这个 Issue 记为完成。")
		if r.busy == app.OrgReviewMerge {
			what = tx("正在合并…")
		}
		ui.Text(c, what).FontSize(12.5)
	case r.asking:
		busy := r.busy == app.OrgReviewChanges
		areaField(c.Key("flow-changes-text"), pal, &r.text, btnM, !busy).Label(tx("修改意见")).Placeholder(fmt.Sprintf(tx("写要改什么，发给%s，它改完会重新交付"), ct.Name))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			usable := !busy && strings.TrimSpace(r.text) != ""
			if smallUsableButton(c, btnPrimary, tx("发回修改"), usable).Key("flow-changes-send").Clicked() && usable {
				s.flowReviewDo(ch, it, r, app.OrgReviewChanges)
			}
			if smallUsableButton(c, btnSecondary, tx("取消"), !busy).Key("flow-changes-cancel").Clicked() && !busy {
				r.asking = false
			}
		})
	}
}

// flowReviewDiff draws the pull request's diff in the pane: a line per
// file, opened by a click (all of them when there are few), as the task's
// changes are. A diff not read yet, or read before the card moved to a new
// round, is read now.
func (s *Shell) flowReviewDiff(c *ui.Context, pal *palette, ch *botChat, it *app.BoardItem, r *flowReview) {
	if !r.loaded && r.busy == "" && r.diffErr == "" {
		s.flowReviewDo(ch, it, r, app.OrgReviewDiff)
	}
	if r.diffErr != "" {
		ui.Text(c, r.diffErr).FontSize(12).TextColor(c.Theme().Danger).MaxLines(4).Ellipsis("…")
		if smallButton(c, btnSecondary, tx("重试")).Key("flow-diff-retry").AlignSelf(ui.Start).Clicked() && r.busy == "" {
			r.diffErr = ""
		}
		return
	}
	if !r.loaded {
		spaceHint(c, tx("正在读取改动…"))
		return
	}
	if len(r.files) == 0 {
		spaceHint(c, tx("这个 PR 没有改动"))
		return
	}
	added, removed := 0, 0
	for _, f := range r.files {
		added, removed = added+f.Added, removed+f.Removed
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(tx("%d 个文件"), len(r.files))).FontSize(12).TextColor(pal.subtle)
		changeStat(c, pal, pal.content, added, removed)
	})
	for _, f := range r.files {
		key := "flow-diff:" + it.ID + "\x00" + f.Path
		row := ui.Row(c).Key(key).Gap(8).Padding(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("展开 %s"), f.Path))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			tag(c, pal, tx(diffStatusLabels[f.Status]))
			ui.Text(c, f.Path).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12.5)
			changeStat(c, pal, pal.content, f.Added, f.Removed)
		})
		if row.Clicked() {
			r.open[key] = !r.open[key]
		}
		if !r.open[key] {
			continue
		}
		switch {
		case f.Binary:
			spaceHint(c, tx("二进制文件"))
		default:
			s.drawDiff(c, pal, diffDraw{lines: linediff.Patch(f.Text), path: f.Path, noHead: true, key: key, open: r.open, fold: diffFold})
		}
	}
	if r.truncated {
		spaceHint(c, tx("改动太长，只显示了前面一部分"))
	}
}

// flowReviewFiles is how many files of a diff open by themselves.
const flowReviewFiles = 3

// flowReviewDo runs a review action through the 连廊 plugin and puts its
// answer on the card.
func (s *Shell) flowReviewDo(ch *botChat, it *app.BoardItem, r *flowReview, action string) {
	p := *it.Project
	text := strings.TrimSpace(r.text)
	r.busy = action
	if action == app.OrgReviewDiff {
		r.diffErr = ""
	} else {
		r.err = ""
	}
	go func() {
		out, err := s.App.OrgCodeReview(context.Background(), &p, action, text)
		if err == nil && !out.OK {
			err = errors.New(out.Detail)
		}
		s.post(func() {
			r.busy = ""
			if err != nil {
				if action == app.OrgReviewDiff {
					r.diffErr = describe(err)
				} else {
					r.err = describe(err)
				}
				return
			}
			switch action {
			case app.OrgReviewDiff:
				r.files, r.truncated, r.loaded = worktree.ParseGitDiff(out.Diff), out.Truncated, true
				if len(r.files) <= flowReviewFiles {
					for _, f := range r.files {
						r.open["flow-diff:"+it.ID+"\x00"+f.Path] = true
					}
				}
			case app.OrgReviewMerge:
				r.confirm = false
				r.done = fmt.Sprintf(tx("已合并 PR #%d，连廊会把这个 Issue 记为完成。"), out.Number)
			case app.OrgReviewChanges:
				r.asking, r.text = false, ""
				r.done = tx("修改意见已发回，它改完会重新交付。")
			}
		})
	}()
}

// A work card's plan and its pull request's diff open in the page's pane
// beside the conversation (2026-12-21): opened on the card, they pushed the
// conversation apart.
const (
	flowDetailPlan = "plan"
	flowDetailDiff = "diff"
	// flowDetailW is the pane's width at rest for a card's detail: a diff
	// wants more room than the settings' sidePanelW.
	flowDetailW float32 = 560
)

// flowDetail is the card's plan or diff the bot's pane shows.
type flowDetail struct {
	card, kind string
	title      string
	plan       string // the plan, for flowDetailPlan
	// back is what the pane showed before the detail opened, given back
	// when it closes.
	back string
}

// showing reports whether the pane shows card id's kind of detail.
func (ch *botChat) showing(id, kind string) bool {
	return ch.rail == "detail" && ch.detail != nil && ch.detail.card == id && ch.detail.kind == kind
}

// toggleFlowDetail opens card it's kind of detail in the pane, or closes it
// where the pane shows it already.
func (s *Shell) toggleFlowDetail(c *ui.Context, ch *botChat, it *app.BoardItem, kind, plan string) {
	if ch.showing(it.ID, kind) {
		ch.closeRail()
		return
	}
	back := ch.rail
	if back == "detail" {
		back = ""
		if ch.detail != nil {
			back = ch.detail.back
		}
	}
	ch.detail = &flowDetail{card: it.ID, kind: kind, title: it.Title, plan: plan, back: back}
	ch.rail = "detail"
	// A narrow window covers the conversation with the pane, as 设定 does.
	ch.narrowPanel = s.sheetW(c) < sidePanelW+460
}

// flowDetailPane is the pane of a work card's detail: its plan, or its pull
// request's diff, under a head that names which and closes it.
func (s *Shell) flowDetailPane(c *ui.Context, pal *palette, ct app.Contact, ch *botChat) {
	d := ch.detail
	if d == nil {
		ch.closeRail()
		return
	}
	title, closeLabel := tx("方案"), tx("关闭方案")
	if d.kind == flowDetailDiff {
		title, closeLabel = tx("PR 改动"), tx("关闭改动")
	}
	paneHead(c, pal, paneSpec{title: title, closeLabel: closeLabel, close: ch.closeRail})
	paneBody(c, "bot-detail:"+d.card+":"+d.kind, 8, func() {
		ui.Text(c, d.title).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
		switch d.kind {
		case flowDetailPlan:
			markdown.View(c, openUIMessage(d.plan, false), s.botMarkdown(pal, ch))
		case flowDetailDiff:
			it := s.flowCard(ct, d.card)
			if it == nil || it.Project == nil {
				spaceHint(c, tx("这张卡片已经不在看板上了"))
				return
			}
			s.flowReviewDiff(c, pal, ch, it, ch.flowReviewOf(it))
		}
	})
}

// flowCard is the bot's board card id, nil when the board no longer has it.
func (s *Shell) flowCard(ct app.Contact, id string) *app.BoardItem {
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.ID == id && it.Assignee == ct.ID && (it.Home == "" || it.Home == ct.Home) {
			return it
		}
	}
	return nil
}
