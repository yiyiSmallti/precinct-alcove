package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func (s *Shell) drawSpaceParents(c *ui.Context, d *spaceSheet) {
	t := s.spaceTask(d.task)
	if t == nil {
		spaceHint(c, tx("任务已移除"))
		return
	}
	cards := s.spaceCards()
	blocked := map[tasks.Ref]bool{d.task: true}
	children := map[tasks.Ref][]tasks.Ref{}
	for _, card := range cards {
		parent := card.meta.Placement.Parent
		children[parent] = append(children[parent], card.ref)
	}
	q := []tasks.Ref{d.task}
	for len(q) > 0 {
		for _, child := range children[q[0]] {
			if !blocked[child] {
				blocked[child] = true
				q = append(q, child)
			}
		}
		q = q[1:]
	}
	spaceHint(c, fmt.Sprintf(tx("为「%s」选择父任务。父任务可统一查看子任务的仓库改动。"), taskTitle(t)))
	ui.TextInput(c, &d.search).Label(tx("搜索父任务")).Placeholder(tx("搜索项目或任务名称"))
	choose := func(ref tasks.Ref) {
		p := t.meta.Placement
		p.Parent = ref
		s.setPlacement(d.task, p)
		d.open = false
	}
	if t.meta.Placement.Parent.ID != "" && button(c, btnSecondary, tx("解除父子关系")).Clicked() {
		choose(tasks.Ref{})
	}
	for _, card := range cards {
		label := card.project + " / " + card.meta.Title
		if blocked[card.ref] || !strings.Contains(strings.ToLower(label), strings.ToLower(d.search)) {
			continue
		}
		ui.Row(c).Key(card.ref).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, label).FontSize(13).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
			if t.meta.Placement.Parent == card.ref {
				if smallButton(c, btnGhost, tx("打开父任务")).Clicked() {
					s.openSpaceCard(d, card.ref)
				}
			} else if smallButton(c, btnSecondary, tx("设为父任务")).Label(fmt.Sprintf(tx("设为父任务 %s"), label)).Clicked() {
				choose(card.ref)
			}
		})
	}
}

type spaceRepo struct {
	card spaceCard
	diff *worktree.Diff
	err  error
}

func (s *Shell) readSpaceRepos(d *spaceSheet) {
	d.busy = true
	var repos []spaceRepo
	children := map[tasks.Ref][]spaceCard{}
	cards := s.spaceCards()
	var queue []spaceCard
	for _, card := range cards {
		if card.ref == d.task {
			queue = append(queue, card)
		}
		p := card.meta.Placement.Parent
		children[p] = append(children[p], card)
	}
	seen := map[tasks.Ref]bool{}
	paths := map[string]bool{}
	for len(queue) > 0 {
		card := queue[0]
		queue = queue[1:]
		if seen[card.ref] {
			continue
		}
		seen[card.ref] = true
		queue = append(queue, children[card.ref]...)
		wt := card.meta.Worktree
		if wt != nil {
			if paths[wt.Path] {
				continue
			}
			paths[wt.Path] = true
		}
		repos = append(repos, spaceRepo{card: card})
	}
	slices.SortStableFunc(repos, func(a, b spaceRepo) int {
		if a.card.ref == d.task {
			return -1
		}
		if b.card.ref == d.task {
			return 1
		}
		return a.card.meta.CreatedAt.Compare(b.card.meta.CreatedAt)
	})
	go func() {
		for i, r := range repos {
			if wt := r.card.meta.Worktree; wt != nil {
				repos[i].diff, repos[i].err = s.App.WorkspaceDiff(r.card.ref.Workspace, wt)
			}
		}
		s.post(func() { d.repos = repos; d.busy = false })
	}()
}

func (s *Shell) drawSpaceRepos(c *ui.Context, pal *palette, d *spaceSheet) {
	t := s.spaceTask(d.task)
	if t == nil {
		spaceHint(c, tx("任务已移除"))
		return
	}
	spaceHint(c, tx("挂载会在所选项目新建独立副本及子任务。打开子任务即可在该仓库中工作。解除关联不会删除文件。"))
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, taskTitle(t)).FontSize(13).FontWeight(600).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if usableButton(c, btnSecondary, tx("刷新改动"), !d.busy).Clicked() {
			s.readSpaceRepos(d)
		}
		if !t.isTerminal() {
			usableButton(c, btnPrimary, tx("挂载仓库"), !d.busy).PopoverMenuButton(func(m *ui.Menu) {
				count := 0
				for _, w := range s.projects() {
					if w.ID == d.task.Workspace || w.OwnerName() != workspace.Personal {
						continue
					}
					count++
					if m.Item(s.wsName(w) + " · " + shortDir(w.Dir)).Chosen() {
						d.busy, d.msg = true, ""
						go func() {
							child, err := s.App.AttachRepository(d.task, w.ID)
							s.post(func() {
								d.busy = false
								if err != nil {
									d.msg = describe(err)
									return
								}
								s.withLocalState(func() {
									if !s.indexed(w.ID, child.ID) {
										s.index[w.ID] = append(s.index[w.ID], child)
									}
									if v := s.views[w.ID]; v != nil {
										s.addIndexed(v)
									}
								})
								if !s.isRemote() && s.space.sheet == d {
									s.readSpaceRepos(d)
								}
							})
						}()
					}
				}
				if count == 0 {
					m.Item(tx("请先添加其他个人仓库")).Disabled(true)
				}
			})
		}
	})
	for _, r := range d.repos {
		card := r.card
		ui.Column(c).Key(card.ref).Padding(12).Radius(radM).Border(1, pal.edge).Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, card.project+" / "+card.meta.Title).FontSize(13).FontWeight(600).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if card.ref != d.task && smallUsableButton(c, btnGhost, tx("解除关联"), !d.busy).Clicked() {
					p := card.meta.Placement
					p.Parent = tasks.Ref{}
					s.setPlacement(card.ref, p)
					s.readSpaceRepos(d)
				}
				if smallButton(c, btnSecondary, tx("打开任务")).Clicked() {
					s.openSpaceCard(d, card.ref)
				}
			})
			if r.err != nil {
				spaceHint(c, describe(r.err))
				return
			}
			if r.diff == nil {
				spaceHint(c, tx("此任务没有独立副本"))
				return
			}
			wt := card.meta.Worktree
			spaceHint(c, fmt.Sprintf(tx("%s · %d 个文件 · %s"), wt.Branch, len(r.diff.Files), wt.Path))
			for _, f := range r.diff.Files {
				key := wt.Path + "\x00" + f.Path
				row := ui.Row(c).Key(key).Gap(8).Padding(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Label(fmt.Sprintf(tx("展开 %s"), f.Path))
				if row.Hovered() {
					row.Background(pal.hover)
				}
				row.Children(func() {
					tag(c, pal, diffStatusLabels[f.Status])
					ui.Text(c, f.Path).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(13)
					changeStat(c, pal, pal.content, f.Added, f.Removed)
				})
				if row.Clicked() {
					d.expanded[key] = !d.expanded[key]
				}
				if !d.expanded[key] {
					continue
				}
				switch {
				case f.Binary:
					spaceHint(c, tx("二进制文件"))
				case f.TooBig:
					spaceHint(c, tx("文件太大，未显示"))
				default:
					s.drawDiff(c, pal, diffDraw{lines: linediff.Patch(f.Text), path: f.Path, noHead: true, key: key, open: d.expanded, fold: diffFold})
				}
			}
		})
	}
}
