package shell

import (
	"context"
	"fmt"
	"path"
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
			ui.Text(c, "正在处理 "+r.Operation+"，解决冲突后再继续。").FontSize(12)
			if r.Operation == "rebase" || r.Operation == "merge" {
				ui.Row(c).Gap(4).Children(func() {
					if smallUsableButton(c, btnSecondary, "继续", len(conflicts) == 0).Clicked() {
						p.request(gitops.Request{Action: gitops.Continue})
					}
					if removalButton(c, "中止").Clicked() {
						p.request(gitops.Request{Action: gitops.Abort})
					}
				})
			}
		} else {
			p.remote(c)
			areaField(c, pal, &p.message, btnS, true).Lines(2, 6).Placeholder("填写提交说明").Label("提交说明")
			ui.Row(c).Gap(4).Children(func() {
				if smallUsableButton(c, btnPrimary, fmt.Sprintf("提交 (%d)", len(staged)), len(staged) > 0 && len(conflicts) == 0 && strings.TrimSpace(p.message) != "").Label("提交暂存改动").Clicked() {
					p.request(gitops.Request{Action: gitops.Commit, Message: p.message})
				}
				if smallUsableButton(c, btnGhost, "修订提交", r.Head != "" && len(conflicts) == 0).Tooltip("留空沿用上次提交说明").Clicked() {
					p.request(gitops.Request{Action: gitops.Amend, Message: p.message})
				}
			})
		}
	}
	if len(r.Changes) == 0 {
		ui.Text(c, "没有未提交的改动").FontSize(12).TextColor(pal.subtle)
	}
	for _, f := range conflicts {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			sourceText(c, "冲突 · "+f.Path).TextColor(c.Theme().Danger)
			if !p.readOnly && smallButton(c, btnSecondary, "标记已解决").Label("标记已解决 "+f.Path).Clicked() {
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
	if dir != "" {
		label = path.Base(dir) + "/"
	}
	ui.Row(c).Key(key).Padding(0, 0, 0, float32(min(depth, 3)*8)).Gap(4).AlignItems(ui.Center).Children(func() {
		icon := icChevron
		if p.collapsed[key] {
			icon = icForward
		}
		ui.Icon(c, icon).Size(12, 12).TextColor(pal.subtle).Shrink(0)
		if sourceText(c, fmt.Sprintf("%s (%d)", label, len(files))).FontWeight(600).Label(key).Cursor(ui.CursorPointer).Focusable().Clicked() {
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
			title = "子模块 · " + name
			if !p.repo.CanOpenSubmodules() {
				title += " · 仅显示指针"
			} else if f.Dirty {
				title += " · 内部改动"
			}
		}
		ui.Row(c).Key(key+":"+f.Path).Gap(4).Padding(0, 0, 0, float32(min(depth, 3)*8)).AlignItems(ui.Center).Children(func() {
			if sourceText(c, title).Label("查看差异 " + f.Path).Tooltip(f.Path).Cursor(ui.CursorPointer).Focusable().Clicked() {
				repo := p.repo
				p.preview(f.Path, func(ctx context.Context) (string, error) { return repo.Diff(ctx, f, staged) })
			}
			if f.Submodule && p.repo.CanOpenSubmodules() && smallButton(c, btnGhost, "进入").Label("进入子模块 "+f.Path).Clicked() {
				p.enter(st, f)
			}
			p.fileActions(c, pal, staged, f.Path, children, false)
		})
	}
	if n < len(order) && smallButton(c, btnGhost, "显示更多文件").Clicked() {
		p.more[key] += 100
	}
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
	label := sourceLabels[a]
	if name == "" {
		name = "全部"
		label = "全部" + label
	}
	// Icons, so a narrow panel keeps its room for the file names.
	icon := icPlus
	if staged {
		icon = icMinus
	}
	if len(paths) > 0 && smallIconButton(c, pal, icon, label).Label(sourceLabels[a]+" "+name).Shrink(0).Clicked() {
		p.request(gitops.Request{Action: a, Paths: paths})
	}
	if len(discard) > 0 {
		title := "丢弃 " + name
		if staged {
			title = "丢弃已暂存 " + name
		}
		if bulk {
			title += fmt.Sprintf("（%d 个文件）", len(discard))
		}
		if smallIconButton(c, pal, icTrash, title).Shrink(0).Clicked() {
			p.request(gitops.Request{Action: d, Paths: discard})
		}
	}
}

func (p *sourcePanel) enter(st *sideState, f gitops.Change) {
	if p.busy != "" {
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
				p.failure = err.Error()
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
	if p.busy != "" {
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
			raw = "差异过大，未显示"
		case raw == "":
			raw = "没有可显示的文本差异"
		case strings.Count(raw, "diff --git ") <= 1 && strings.Contains(raw, "@@ "):
			lines = linediff.Patch(raw)
			if len(lines) > 0 {
				raw = ""
			}
		}
		p.shell.post(func() {
			p.busy = ""
			if err != nil {
				p.failure = err.Error()
				return
			}
			p.patchTitle, p.patch, p.raw = title, lines, raw
			p.expanded = map[string]bool{}
		})
	}()
}
