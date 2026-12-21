package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// flowReview is a work card's review of its organisation pull request in
// the bot's conversation, so the owner does not leave Alcove for Gitea
// (2026-12-21): 看改动 opens the pull request's diff on the card, 合并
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

	diffOpen  bool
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
		*r = flowReview{stamp: it.UpdatedAt, open: map[string]bool{}, diffOpen: r.diffOpen}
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
	if r.diffOpen {
		label = tx("收起改动")
	}
	if smallButton(c, btnSecondary, label).Key("flow-diff").Clicked() {
		r.diffOpen = !r.diffOpen
		if r.diffOpen && !r.loaded && r.busy == "" {
			s.flowReviewDo(ch, it, r, app.OrgReviewDiff)
		}
	}
}

// flowReviewBody is what the review puts under the card's buttons: why an
// action failed, what it did, the merge's question, the box for the
// changes, the diff.
func (s *Shell) flowReviewBody(c *ui.Context, pal *palette, ch *botChat, ct app.Contact, it *app.BoardItem, r *flowReview) {
	t := c.Theme()
	if r.diffOpen && !r.loaded && r.busy == "" && r.err == "" {
		// Opened before the card moved: read the new round's diff.
		s.flowReviewDo(ch, it, r, app.OrgReviewDiff)
	}
	if r.err != "" {
		ui.Text(c, r.err).FontSize(12).TextColor(t.Danger).MaxLines(4).Ellipsis("…")
	}
	if r.done != "" {
		ui.Text(c, r.done).FontSize(12.5).TextColor(t.TextMuted)
	}
	switch {
	case r.done != "":
	case r.confirm:
		what := tx("用你的 Gitea 账号合并这个 PR，合并后连廊把这个 Issue 记为完成。")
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
	if r.diffOpen {
		s.flowReviewDiff(c, pal, it, r)
	}
}

// flowReviewDiff draws the pull request's diff on the card: a line per
// file, opened by a click (all of them when there are few), as the task's
// changes are.
func (s *Shell) flowReviewDiff(c *ui.Context, pal *palette, it *app.BoardItem, r *flowReview) {
	if !r.loaded {
		if r.busy == app.OrgReviewDiff {
			spaceHint(c, tx("正在读取改动…"))
		}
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
	r.busy, r.err = action, ""
	go func() {
		out, err := s.App.OrgCodeReview(context.Background(), &p, action, text)
		if err == nil && !out.OK {
			err = errors.New(out.Detail)
		}
		s.post(func() {
			r.busy = ""
			if err != nil {
				r.err = describe(err)
				if action == app.OrgReviewDiff {
					r.diffOpen = false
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
