package shell

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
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
	open      map[string]bool // gaps opened in the diff
	// sel is the file of the tree whose diff shows; shut the tree's closed
	// folders.
	sel  string
	shut map[string]bool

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
		r = &flowReview{stamp: it.UpdatedAt, open: map[string]bool{}, shut: map[string]bool{}}
		ch.flowReviews[it.ID] = r
	}
	if !r.stamp.Equal(it.UpdatedAt) && r.busy == "" {
		// The file looked at stays chosen in the new round's diff.
		*r = flowReview{stamp: it.UpdatedAt, open: map[string]bool{}, shut: r.shut, sel: r.sel}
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

// flowReviewDiff draws the pull request's diff in the pane, in two columns
// that each scroll by themselves: its files as a tree, as the files column
// draws a folder, and beside it the diff of the file chosen in it (the
// first at the start). A diff not read yet, or read before the card moved
// to a new round, is read now.
func (s *Shell) flowReviewDiff(c *ui.Context, pal *palette, ch *botChat, it *app.BoardItem, r *flowReview) {
	if !r.loaded && r.busy == "" && r.diffErr == "" {
		s.flowReviewDo(ch, it, r, app.OrgReviewDiff)
	}
	if r.diffErr != "" || !r.loaded || len(r.files) == 0 {
		paneBody(c, "flow-diff-state:"+it.ID, 8, func() {
			ui.Text(c, it.Title).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
			switch {
			case r.diffErr != "":
				ui.Text(c, r.diffErr).FontSize(12).TextColor(c.Theme().Danger).MaxLines(4).Ellipsis("…")
				if smallButton(c, btnSecondary, tx("重试")).Key("flow-diff-retry").AlignSelf(ui.Start).Clicked() && r.busy == "" {
					r.diffErr = ""
				}
			case !r.loaded:
				spaceHint(c, tx("正在读取改动…"))
			default:
				spaceHint(c, tx("这个 PR 没有改动"))
			}
		})
		return
	}
	added, removed := 0, 0
	chosen := -1
	for i, f := range r.files {
		added, removed = added+f.Added, removed+f.Removed
		if f.Path == r.sel {
			chosen = i
		}
	}
	rows := prTree(r.files, r.shut)
	if chosen < 0 {
		// Nothing chosen yet, or a new round without that file: the
		// tree's first file.
		for _, row := range prTree(r.files, nil) {
			if row.file >= 0 {
				chosen, r.sel = row.file, row.path
				break
			}
		}
	}
	ui.Column(c).Padding(12, 16, 8).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, it.Title).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("%d 个文件"), len(r.files))).FontSize(12).TextColor(pal.subtle)
			changeStat(c, pal, pal.content, added, removed)
			if r.truncated {
				ui.Text(c, tx("改动太长，只显示了前面一部分")).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
	})
	if s.bots.diffTreeW == 0 {
		s.bots.diffTreeW = flowTreeW
	}
	tree := func() {
		ui.Column(c).Key("flow-tree:" + it.ID).Grow(1).MinHeight(0).Children(func() {
			ui.Scroll(c).Key("flow-tree-scroll:" + it.ID).Grow(1).Children(func() {
				ui.Column(c).Padding(8, 8, paneInset).Children(func() {
					for _, row := range rows {
						var f *worktree.FileDiff
						if row.file >= 0 {
							f = &r.files[row.file]
						}
						prTreeLine(c, pal, r, row, f)
					}
				})
			})
		})
	}
	file := func() {
		f := r.files[chosen]
		ui.Column(c).Key("flow-file:" + f.Path).Grow(1).MinHeight(0).MinWidth(0).Children(func() {
			ui.Column(c).Gap(2).Padding(8, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					fileTypeIcon(c, pal, f.Path, 14)
					ui.Text(c, path.Base(f.Path)).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					ui.Text(c, tx(diffStatusLabels[f.Status])).FontSize(11.5).TextColor(pal.subtle).Shrink(0)
					changeStat(c, pal, pal.content, f.Added, f.Removed)
				})
				if dir := path.Dir(f.Path); dir != "." {
					ui.Text(c, dir).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(f.Path)
				}
			})
			key := "flow-diff:" + it.ID + "\x00" + f.Path
			ui.Scroll(c).Key(key).Grow(1).Children(func() {
				ui.Column(c).Padding(8, 12, paneInset).Children(func() {
					if f.Binary {
						spaceHint(c, tx("二进制文件"))
						return
					}
					s.drawDiff(c, pal, diffDraw{lines: linediff.Patch(f.Text), path: f.Path, noHead: true, key: key, open: r.open, fold: diffFold})
				})
			})
		})
	}
	ui.Split(c, &s.bots.diffTreeW, tree, file).Grow(1).MinHeight(0)
}

// prTreeRow is one row of a pull request's file tree: a folder (file -1),
// those holding just one folder joined with it, or a file of the diff.
type prTreeRow struct {
	name, path  string
	file, depth int
}

// prTree lays a diff's files out as a tree: in a folder its folders first,
// then its files, each by name; a folder holding only one folder is one row
// with it (src/main/java); the folders in shut are closed.
func prTree(files []worktree.FileDiff, shut map[string]bool) []prTreeRow {
	type dir struct {
		name, path string
		dirs       map[string]*dir
		files      []int
	}
	root := &dir{dirs: map[string]*dir{}}
	for i, f := range files {
		d := root
		parts := strings.Split(f.Path, "/")
		for _, p := range parts[:len(parts)-1] {
			next := d.dirs[p]
			if next == nil {
				next = &dir{name: p, path: path.Join(d.path, p), dirs: map[string]*dir{}}
				d.dirs[p] = next
			}
			d = next
		}
		d.files = append(d.files, i)
	}
	var rows []prTreeRow
	var walk func(d *dir, depth int)
	walk = func(d *dir, depth int) {
		for _, name := range slices.Sorted(maps.Keys(d.dirs)) {
			sub, label := d.dirs[name], name
			for len(sub.files) == 0 && len(sub.dirs) == 1 {
				for _, only := range sub.dirs {
					sub = only
				}
				label += "/" + sub.name
			}
			rows = append(rows, prTreeRow{name: label, path: sub.path, file: -1, depth: depth})
			if !shut[sub.path] {
				walk(sub, depth+1)
			}
		}
		slices.SortFunc(d.files, func(a, b int) int { return strings.Compare(path.Base(files[a].Path), path.Base(files[b].Path)) })
		for _, i := range d.files {
			rows = append(rows, prTreeRow{name: path.Base(files[i].Path), path: files[i].Path, file: i, depth: depth})
		}
	}
	walk(root, 0)
	return rows
}

// prTreeLine is a row of the tree, drawn as the files column draws one: a
// folder opens and closes, a file is chosen, its name in its change's
// color with the change's letter. A pull request's tree runs deep (a Java
// package is four folders) in a narrow column, so it steps in half as far
// as the files column and leaves a file's lines to its head beside it: the
// name keeps the room.
func prTreeLine(c *ui.Context, pal *palette, r *flowReview, row prTreeRow, f *worktree.FileDiff) {
	line := ui.Row(c).Key("flow-tree-row:"+row.path).Height(28).Gap(8).Padding(0, 8, 0, float32(8+min(row.depth, 12)*8)).
		AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).Focusable().Label(row.name).Transition(fade)
	switch {
	case f != nil && r.sel == row.path:
		line.Background(pal.selected)
	case line.Hovered():
		line.Background(pal.hover)
	}
	line.Children(func() {
		ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
			if f == nil {
				arrow := ui.Icon(c, icChevron).Size(10, 10).TextColor(pal.subtle)
				target := float32(0)
				if r.shut[row.path] {
					target = -90
				}
				arrow.Rotate(arrow.AnimateTo("turn", target, ui.Snappy))
			}
		})
		if f == nil {
			ui.Icon(c, icFolder).Size(14, 14).TextColor(c.Theme().Accent.Alpha(0.8)).Shrink(0)
			ui.Text(c, row.name).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(row.path)
			return
		}
		fileTypeIcon(c, pal, row.path, 14)
		name := ui.Text(c, row.name).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).
			Tooltip(fmt.Sprintf("%s  +%d −%d", row.path, f.Added, f.Removed))
		st := fileops.GitFileStatus(f.Status)
		if col, ok := gitColor(c, pal, st); ok {
			name.TextColor(col)
			if b := st.Badge(); b != "" {
				ui.Text(c, b).FontSize(10.5).FontWeight(600).TextColor(col).Shrink(0).Tooltip(tx(diffStatusLabels[f.Status]))
			}
		}
	})
	if line.Clicked() {
		if f == nil {
			r.shut[row.path] = !r.shut[row.path]
		} else {
			r.sel = row.path
		}
	}
}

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
	// flowDetailW is the pane's width at rest for a card's plan, wider
	// than the settings' sidePanelW.
	flowDetailW float32 = 560
	// flowDiffW is the pane's width at rest for a pull request's diff: its
	// tree, flowTreeW wide, and the chosen file's diff side by side. For
	// it the pane squeezes the conversation down to flowDiffRoom.conv.
	flowDiffW float32 = 900
	flowTreeW float32 = 280
)

// flowDiffRoom is the room of the pane that shows a pull request's diff.
var flowDiffRoom = paneRoom{conv: 340, most: 1600}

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
	if d.kind == flowDetailDiff {
		if it := s.flowCard(ct, d.card); it != nil && it.Project != nil {
			s.flowReviewDiff(c, pal, ch, it, ch.flowReviewOf(it))
			return
		}
	}
	paneBody(c, "bot-detail:"+d.card+":"+d.kind, 8, func() {
		ui.Text(c, d.title).FontSize(13).FontWeight(600).MaxLines(2).Ellipsis("…")
		if d.kind == flowDetailPlan {
			markdown.View(c, d.plan, s.botMarkdown(pal, ch))
			return
		}
		spaceHint(c, tx("这张卡片已经不在看板上了"))
	})
}

// flowCard is the bot's board card id, nil when the board no longer has it.
func (s *Shell) flowCard(ct app.Contact, id string) *app.BoardItem {
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if isOrchCard(*it) {
			continue
		}
		if it.ID == id && it.Assignee == ct.ID && (it.Home == "" || it.Home == ct.Home) {
			return it
		}
	}
	return nil
}
