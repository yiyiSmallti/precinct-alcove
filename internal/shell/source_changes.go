package shell

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

func (p *sourcePanel) changes(c *ui.Context, pal *palette, st *sideState) {
	r := p.repo
	var staged, work, conflicts []gitops.Change
	for _, f := range r.Changes {
		if f.Conflict {
			conflicts = append(conflicts, f)
			continue
		}
		if f.Index != '.' {
			staged = append(staged, f)
		}
		if f.Work != '.' {
			work = append(work, f)
		}
	}
	if !p.readOnly {
		if r.Operation != "" {
			ui.Text(c, fmt.Sprintf(tx("正在处理 %s，解决冲突后再继续。"), r.Operation)).FontSize(12)
			if r.Operation == "rebase" || r.Operation == "merge" {
				ui.Row(c).Gap(4).Children(func() {
					if smallUsableButton(c, btnSecondary, tx("继续"), len(conflicts) == 0).Clicked() {
						p.request(gitops.Request{Action: gitops.Continue})
					}
					if removalButton(c, tx("中止")).Clicked() {
						p.request(gitops.Request{Action: gitops.Abort})
					}
				})
			}
		} else {
			p.remote(c)
			areaField(c, pal, &p.message, btnS, true).Lines(2, 6).Placeholder(tx("填写提交说明")).Label(tx("提交说明"))
			ui.Row(c).Gap(4).Children(func() {
				if smallUsableButton(c, btnPrimary, fmt.Sprintf(tx("提交 (%d)"), len(staged)), len(staged) > 0 && len(conflicts) == 0 && strings.TrimSpace(p.message) != "").Label(tx("提交暂存改动")).Clicked() {
					p.request(gitops.Request{Action: gitops.Commit, Message: p.message})
				}
				if smallUsableButton(c, btnGhost, tx("修订提交"), r.Head != "" && len(conflicts) == 0).Tooltip(tx("留空沿用上次提交说明")).Clicked() {
					p.request(gitops.Request{Action: gitops.Amend, Message: p.message})
				}
			})
		}
	}
	if len(r.Changes) == 0 {
		ui.Text(c, tx("没有未提交的改动")).FontSize(12).TextColor(pal.subtle)
	}
	for _, f := range conflicts {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			sourceText(c, tx("冲突 · ")+f.Path).TextColor(c.Theme().Danger)
			if !p.readOnly && smallButton(c, btnSecondary, tx("标记已解决")).Label(tx("标记已解决 ")+f.Path).Clicked() {
				p.request(gitops.Request{Action: gitops.Stage, Paths: []string{f.Path}})
			}
		})
	}
	show := func(on bool, files []gitops.Change) {
		if len(files) > 0 {
			p.group(c, pal, st, on, "", files, 0)
		}
	}
	if p.shell.settings.Git.WorkFirst {
		show(false, work)
		show(true, staged)
	} else {
		show(true, staged)
		show(false, work)
	}
}

// Group paths by their next component. Actions always use the entire
// group, even when some rows are folded or below the current page.
func (p *sourcePanel) group(c *ui.Context, pal *palette, st *sideState, staged bool, dir string, files []gitops.Change, depth int) {
	label := "未暂存"
	if staged {
		label = "已暂存"
	}
	key := label + ":" + dir
	label = tx(label)
	if dir != "" {
		label = path.Base(dir) + "/"
	}
	ui.Row(c).Key(key).Padding(0, 0, 0, float32(min(depth, 3)*8)).Gap(4).AlignItems(ui.Center).Children(func() {
		if sourceRow(c, pal, key, func() {
			icon := icChevron
			if p.collapsed[key] {
				icon = icForward
			}
			ui.Icon(c, icon).Size(12, 12).TextColor(pal.subtle).Shrink(0)
			sourceText(c, fmt.Sprintf("%s (%d)", label, len(files))).FontWeight(600)
		}) {
			p.collapsed[key] = !p.collapsed[key]
		}
		p.fileActions(c, pal, staged, dir, files, true)
	})
	if p.collapsed[key] {
		return
	}
	groups := map[string][]gitops.Change{}
	var order []string
	flat := p.shell.settings.Git.FlatFiles
	for _, f := range files {
		name, _, nested := strings.Cut(strings.TrimPrefix(f.Path, dir), "/")
		if flat {
			name = f.Path
		} else if nested {
			name += "/"
		}
		if _, ok := groups[name]; !ok {
			order = append(order, name)
		}
		groups[name] = append(groups[name], f)
	}
	n := min(len(order), 100+p.more[key])
	for _, name := range order[:n] {
		children := groups[name]
		if strings.HasSuffix(name, "/") {
			p.group(c, pal, st, staged, dir+name, children, depth+1)
			continue
		}
		f := children[0]
		if folder, base := path.Split(name); folder != "" {
			// The name first: a narrow panel cuts the end.
			name = base + "  " + strings.TrimSuffix(folder, "/")
		}
		code := f.Work
		if staged {
			code = f.Index
		}
		title := string(code) + "  " + name
		if staged && f.OldPath != "" {
			title = f.OldPath + " → " + name
		}
		if f.Submodule {
			title = tx("子模块 · ") + name
			if !p.repo.CanOpenSubmodules() {
				title += tx(" · 仅显示指针")
			} else if f.Dirty {
				title += tx(" · 内部改动")
			}
		}
		ui.Row(c).Key(key+":"+f.Path).Gap(4).Padding(0, 0, 0, float32(min(depth, 3)*8)).AlignItems(ui.Center).Children(func() {
			if sourceRow(c, pal, tx("查看差异 ")+f.Path, func() { sourceText(c, title).Tooltip(f.Path) }) {
				repo := p.repo
				p.preview(f.Path, func(ctx context.Context) (string, error) { return repo.Diff(ctx, f, staged) })
			}
			if f.Submodule && p.repo.CanOpenSubmodules() && smallButton(c, btnGhost, tx("进入")).Label(tx("进入子模块 ")+f.Path).Clicked() {
				p.enter(st, f)
			}
			p.fileActions(c, pal, staged, f.Path, children, false)
		})
	}
	if n < len(order) && smallButton(c, btnGhost, tx("显示更多文件")).Clicked() {
		p.more[key] += 100
	}
}

// sourceRow is the part of a row of changes that answers a click (a folder
// folds, a file shows its diff): the whole height of the row rather than the
// line of text in it. It reports a click.
func sourceRow(c *ui.Context, pal *palette, label string, body func()) bool {
	r := ui.Row(c).Height(btnS.h).Grow(1).Basis(0).MinWidth(0).Gap(4).AlignItems(ui.Center).Radius(radS).
		Cursor(ui.CursorPointer).Focusable().Label(label).Transition(fade)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(body)
	return r.Clicked()
}

func (p *sourcePanel) fileActions(c *ui.Context, pal *palette, staged bool, name string, files []gitops.Change, bulk bool) {
	if p.readOnly {
		return
	}
	a, d := gitops.Stage, gitops.Discard
	if staged {
		a, d = gitops.Unstage, gitops.DiscardStaged
	}
	var paths, discard []string
	for _, f := range files {
		if staged || f.Stageable() {
			paths = append(paths, f.Path)
		}
		if !f.Submodule && p.repo.Operation == "" {
			discard = append(discard, f.Path)
		}
	}
	label := tx(sourceLabels[a])
	if name == "" {
		name = tx("全部")
		label = fmt.Sprintf(tx("全部%s"), label)
	}
	// Icons, so a narrow panel keeps its room for the file names.
	icon := icPlus
	if staged {
		icon = icMinus
	}
	if len(paths) > 0 && smallIconButton(c, pal, icon, label).Label(tx(sourceLabels[a])+" "+name).Shrink(0).Clicked() {
		p.request(gitops.Request{Action: a, Paths: paths})
	}
	if len(discard) > 0 {
		title := fmt.Sprintf(tx("丢弃 %s"), name)
		if staged {
			title = fmt.Sprintf(tx("丢弃已暂存 %s"), name)
		}
		if bulk {
			title += txn("（%d 个文件）", len(discard))
		}
		if smallIconButton(c, pal, icTrash, title).Shrink(0).Clicked() {
			p.request(gitops.Request{Action: d, Paths: discard})
		}
	}
}

func (p *sourcePanel) enter(st *sideState, f gitops.Change) {
	if p.afterRead(func(*gitops.Snapshot) {
		if slices.Contains(p.repo.Changes, f) {
			p.enter(st, f)
		}
	}) || p.busy != "" {
		return
	}
	p.busy = "读取子模块"
	repo := p.repo
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sub, err := repo.Submodule(ctx, f)
		p.shell.post(func() {
			p.busy = ""
			if err != nil {
				p.failure = tx(err.Error())
				return
			}
			if st.source != p {
				return
			}
			child := newSource(p.shell, p.ws, sub.Root)
			child.parent, child.repo = p, sub
			st.source = child
		})
	}()
}

func (p *sourcePanel) preview(title string, read func(context.Context) (string, error)) {
	if p.afterRead(func(*gitops.Snapshot) { p.preview(title, read) }) || p.busy != "" {
		return
	}
	p.busy = "读取差异"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		raw, err := read(ctx)
		var lines []linediff.Line
		switch {
		case len(raw) > 2<<20 || strings.Count(raw, "\n") > 5000:
			raw = tx("差异过大，未显示")
		case raw == "":
			raw = tx("没有可显示的文本差异")
		case strings.Count(raw, "diff --git ") <= 1 && strings.Contains(raw, "@@ "):
			lines = linediff.Patch(raw)
			if len(lines) > 0 {
				raw = ""
			}
		}
		p.shell.post(func() {
			p.busy = ""
			if err != nil {
				p.failure = tx(err.Error())
				return
			}
			p.patchTitle, p.patch, p.raw = title, lines, raw
			p.expanded = map[string]bool{}
		})
	}()
}
