package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

// Stacked pull requests: a task whose copy started from another task's
// branch (worktree.Info.Stack) stands on it. Its request goes to that
// branch; once the one under it is merged, it goes back to the branch that
// one went to, with that branch merged in.

// restackState is the 改回目标分支 of a stacked task: asking while the user
// reads what it does, busy while it runs.
type restackState struct {
	asking, busy bool
	conflict     bool // the last merge stopped at conflicts
	err, note    string
}

// stackUnder is the task tk stands on, nil when it stands on none or that
// task is gone (gone reports which).
func stackUnder(v *wsView, tk *taskView) (under *taskView, gone bool) {
	wt := tk.meta.Worktree
	if wt == nil || wt.Stack == nil {
		return nil, false
	}
	under = v.tasks[wt.Stack.Task]
	return under, under == nil
}

// taskStack is the stack tk is in, bottom first: the tasks under it, tk,
// then those standing on it and on them. One task alone is no stack.
func taskStack(v *wsView, tk *taskView) []*taskView {
	seen := map[string]bool{tk.meta.ID: true}
	var below []*taskView
	for at := tk; ; {
		under, _ := stackUnder(v, at)
		if under == nil || seen[under.meta.ID] {
			break
		}
		seen[under.meta.ID] = true
		below = append(below, under)
		at = under
	}
	slices.Reverse(below)
	layers := append(below, tk)
	var above func(id string)
	above = func(id string) {
		var on []*taskView
		for _, t := range v.tasks {
			if wt := t.meta.Worktree; wt != nil && wt.Stack != nil && wt.Stack.Task == id && !seen[t.meta.ID] {
				on = append(on, t)
			}
		}
		slices.SortFunc(on, func(a, b *taskView) int { return a.meta.CreatedAt.Compare(b.meta.CreatedAt) })
		for _, t := range on {
			seen[t.meta.ID] = true
			layers = append(layers, t)
			above(t.meta.ID)
		}
	}
	above(tk.meta.ID)
	if len(layers) < 2 {
		return nil
	}
	return layers
}

// stackBase is the branch a new request of tk goes to while the task under
// it is not merged: that task's; "" when tk stands on none, or on one
// merged, closed or gone.
func stackBase(v *wsView, tk *taskView) string {
	under, _ := stackUnder(v, tk)
	if under == nil {
		return ""
	}
	if pr := under.pr.pr; pr != nil && pr.State != "open" {
		return ""
	}
	return tk.meta.Worktree.Stack.Branch
}

// restackTarget is the branch tk goes back to once the task under it is
// done with: the one its request was merged into ("" for the repository's
// default when that task is gone); ok is false while it is not merged.
func restackTarget(v *wsView, tk *taskView) (base string, ok bool) {
	under, gone := stackUnder(v, tk)
	if gone {
		return "", true
	}
	if under == nil {
		return "", false
	}
	if pr := under.pr.pr; pr != nil && pr.State == "merged" {
		return pr.Base, true
	}
	return "", false
}

// stackOn opens a new task that stands on tk: its copy starts from tk's
// branch, and its pull request goes there.
func (s *Shell) stackOn(v *wsView, tk *taskView) {
	o := &v.wtOptions
	o.draft = app.WorktreeDraft{Base: tk.meta.Worktree.Branch, Stack: tk.meta.ID, Once: !o.auto}
	o.imported = ""
	s.newTask(v.ws.ID)
}

// canStack reports whether a new task can stand on tk here.
func (s *Shell) canStack(v *wsView, tk *taskView) bool {
	return tk.meta.Worktree != nil && tk.meta.Worktree.Branch != "" && !s.isRemote() && s.worktreeReason(v) == ""
}

// prStack is the 堆叠 section of a task in a stack: every layer with its
// pull request's state, and once the one under it is merged, the way back
// onto the branch that one went to.
func (s *Shell) prStack(c *ui.Context, pal *palette, v *wsView, tk *taskView, rule func()) {
	if !s.prLocal(tk) {
		return
	}
	layers := taskStack(v, tk)
	_, gone := stackUnder(v, tk)
	if layers == nil && !gone {
		if note := tk.pr.restack.note; note != "" {
			// What the last 改回 did, once the task stands on nothing.
			ui.Text(c, note).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
		}
		if pr := tk.pr.pr; pr != nil && pr.State == "open" && s.canStack(v, tk) {
			railLink(c, pal, tx("在这个分支上叠一个任务"), false, func() { s.stackOn(v, tk) })
		}
		return
	}
	t := c.Theme()
	overviewHeading(c, pal, tx("堆叠"), func() {
		if s.canStack(v, tk) && smallIconButton(c, pal, icPlus, tx("在这个分支上叠一个任务")).Clicked() {
			s.stackOn(v, tk)
		}
	})
	if gone {
		ui.Text(c, fmt.Sprintf(tx("下层任务已不在，它的分支是 %s"), tk.meta.Worktree.Stack.Branch)).FontSize(12).TextColor(t.TextMuted).LineHeight(1.45)
	}
	// The top of the stack first, as the branches pile up.
	for i := len(layers) - 1; i >= 0; i-- {
		l := layers[i]
		if l != tk {
			s.refreshPR(v, l)
		}
		branch := ""
		if l.meta.Worktree != nil {
			branch = l.meta.Worktree.Branch
		}
		if overviewRow(c, pal, "stack:"+l.meta.ID, taskTitle(l), l == tk, func() {
			if pr := l.pr.pr; pr != nil {
				m, word := prStateWord(pr)
				stateMarkTip(c, pal, m, word)
			} else {
				stateMarkTip(c, pal, markRest, tx("还没有 PR"))
			}
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				overviewLine(c, taskTitle(l))
				ui.Text(c, branch).FontSize(11.5).Font(pal.mono).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			})
			if pr := l.pr.pr; pr != nil && pr.Number > 0 {
				ui.Text(c, fmt.Sprintf("#%d", pr.Number)).FontSize(12).TextColor(pal.subtle).Shrink(0)
			}
		}) && l != tk {
			s.openTask(v, l.meta.ID)
		}
	}
	s.restackPrompt(c, pal, v, tk)
	if rule != nil {
		rule()
	}
}

// restackPrompt offers, once the task under tk is merged, to send tk's
// request to the branch that one went to and merge that branch in.
func (s *Shell) restackPrompt(c *ui.Context, pal *palette, v *wsView, tk *taskView) {
	base, ok := restackTarget(v, tk)
	r := &tk.pr.restack
	t := c.Theme()
	if r.note != "" {
		ui.Text(c, r.note).FontSize(12).TextColor(t.TextMuted).LineHeight(1.45).Selectable()
	}
	if r.err != "" {
		ui.Text(c, r.err).FontSize(12).TextColor(t.Danger).LineHeight(1.45).Selectable()
	}
	if !ok {
		return
	}
	name := base
	if name == "" {
		name = tx("默认分支")
	}
	if under, _ := stackUnder(v, tk); under != nil && under.pr.pr != nil {
		ui.Text(c, fmt.Sprintf(tx("下层 PR #%d 已合并到 %s。"), under.pr.pr.Number, name)).FontSize(12).LineHeight(1.45)
	}
	pr := tk.pr.pr
	open := pr != nil && pr.State == "open"
	label := fmt.Sprintf(tx("合并 %s"), name)
	if open && pr.Base != base {
		label = fmt.Sprintf(tx("目标分支改成 %s 并合并"), name)
	}
	if !r.asking {
		if smallUsableButton(c, btnSecondary, label, !r.busy && !tk.pr.busy).Clicked() {
			r.asking, r.err, r.note = true, "", ""
		}
		if r.conflict {
			if smallButton(c, btnGhost, tx("交给任务解决冲突")).Clicked() {
				s.restackByAgent(tk, base)
			}
		}
		return
	}
	what := fmt.Sprintf(tx("会把远端的 %s 合并进这个任务的分支（合并提交，不变基、不强推）。"), name)
	if open {
		if pr.Base != base {
			what = fmt.Sprintf(tx("先把 PR #%d 的目标分支改成 %s，再把远端的 %s 合并进这个任务的分支（合并提交，不变基、不强推）。"), pr.Number, name, name)
		}
		what += tx("合并后推送到 PR 的分支。")
	}
	ui.Text(c, what).FontSize(12).LineHeight(1.45)
	ui.Row(c).Gap(8).Children(func() {
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			r.asking = false
		}
		if smallUsableButton(c, btnPrimary, tx("确认"), !r.busy && !tk.pr.busy).Clicked() {
			s.restack(v, tk, base)
		}
	})
}

// restackByAgent asks the task's agent to merge base in, for a merge that
// stopped at conflicts.
func (s *Shell) restackByAgent(tk *taskView, base string) {
	ref := "origin/" + base
	if base == "" {
		ref = tx("远端的默认分支")
	}
	text := fmt.Sprintf(tx("下层的 PR 已经合并。请把 %s 合并进当前分支（用 git merge，不要变基或强推），解决冲突并跑相关测试后推送。"), ref)
	if tk.input != "" {
		text = tk.input + "\n\n" + text
	}
	setDraft(&tk.input, text)
	tk.pr.restack.err, tk.pr.restack.conflict = "", false
}

// restack runs RestackPR for tk in the background; on success tk stands on
// nothing any more.
func (s *Shell) restack(v *wsView, tk *taskView, base string) {
	r := &tk.pr.restack
	r.asking, r.busy, r.err, r.note, r.conflict = false, true, "", "", false
	info := *tk.meta.Worktree
	var pr = tk.pr.pr
	if pr != nil {
		copied := *pr
		pr = &copied
	}
	ws, dir := v.ws.ID, taskDir(v, tk)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		used, err := s.App.RestackPR(ctx, ws, dir, &info, pr, base)
		s.post(func() {
			r.busy = false
			tk.pr.at = time.Time{}
			if err != nil {
				r.err, r.conflict = describe(err), errors.Is(err, worktree.ErrMergeConflict)
				return
			}
			r.note = fmt.Sprintf(tx("已改到 %s 上"), used)
			if wt := tk.meta.Worktree; wt != nil && wt.Stack != nil && v.tasks[tk.meta.ID] == tk {
				off := *wt
				off.Stack = nil
				tk.meta.Worktree = &off
				s.saveTask(v, tk)
			}
		})
	}()
}
