package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func (s *Shell) scanSpace(d *spaceSheet) {
	d.busy, d.review = true, false
	d.selected = map[tasks.Ref]bool{}
	go func() {
		rows, err := s.App.WorkspaceSpace(context.Background())
		s.post(func() {
			d.rows, d.busy = rows, false
			if err != nil {
				d.msg = describe(err)
			}
		})
	}()
}

func (s *Shell) spaceBlock(row app.SpaceRow) string {
	switch {
	case row.Problem != "":
		return tx("无法核实 Git 状态：") + row.Problem
	case row.Block != "":
		return tx(row.Block)
	case row.Git.Dirty:
		return tx("有未提交文件，请先处理")
	case s.isRemote() || s.quitting.Load():
		return tx("不在本机工作区")
	case s.space.cleaning[row.Ref]:
		return tx("清理中")
	}
	ref := row.Ref
	key := "t:" + ref.Workspace + "/" + ref.ID
	if s.diff != nil && s.diff.ws == ref.Workspace && s.diff.taskID == ref.ID {
		return tx("正在查看改动")
	}
	if draft := s.previewDrafts[key]; draft != nil && (strings.TrimSpace(*draft) != "" || len(composerAttach[draft]) > 0) {
		return tx("看板中有未发送的草稿")
	}
	if s.hiddenTasks[ref.Workspace+"\x00"+ref.ID] {
		return tx("移除中")
	}
	if v := s.views[ref.Workspace]; v != nil {
		if s.page == pageWS+ref.Workspace && v.current == ref.ID {
			return tx("当前打开的任务")
		}
		if t := v.tasks[ref.ID]; t != nil {
			for _, fp := range t.side.previews {
				if taskEditLost(v, t, fp) {
					return tx("有未保存的文件")
				}
			}
			if spaceLaunching(t) || t.branch != nil || t.stopping || t.merging || t.run != nil || len(t.queued) > 0 || t.session.Running() || v.waiting(t) || t.term != nil && t.term.alive() {
				return tx("任务正在使用中")
			}
			if t.meta.Pinned || t.meta.UpdatedAt.After(row.Active) || t.meta.Placement.Visited.After(row.Active) {
				return tx("任务已变化，请刷新")
			}
			if strings.TrimSpace(t.input) != "" || len(composerAttach[&t.input]) > 0 {
				return tx("有未发送的草稿")
			}
		}
	}
	return ""
}

func spaceEvidence(row app.SpaceRow) string {
	g := row.Git
	if row.Problem != "" {
		return tx("Git 状态未知")
	}
	parts := []string{}
	if g.Merged {
		parts = append(parts, tx("已合并"))
	} else {
		parts = append(parts, tx("未合并"))
	}
	if g.Unchanged {
		parts = append(parts, tx("无新增提交"))
	}
	if g.Dirty {
		parts = append(parts, tx("有未提交"))
	} else {
		parts = append(parts, tx("无未提交"))
	}
	parts = append(parts, txn("未推送 %d 个提交", g.Unpushed))
	if g.Ignored {
		parts = append(parts, tx("含被忽略的本地文件"))
	}
	if row.Archive {
		parts = append(parts, tx("删除前需确认归档脚本"))
	}
	if row.Linked {
		parts = append(parts, tx("将解除父子关联"))
	}
	return strings.Join(parts, " · ")
}

func (s *Shell) drawSpace(c *ui.Context, pal *palette, d *spaceSheet) {
	if d.busy {
		spaceHint(c, tx("正在检查本机副本…"))
		return
	}
	var total int64
	for _, row := range d.rows {
		total += row.Git.Bytes
	}
	if d.review {
		ui.Text(c, tx("请核对以下风险。将永久删除选中的副本、任务记录和本地会话快照，包括被忽略的文件。已合并分支将尝试删除，未合并分支保留。")).FontSize(13).TextColor(c.Theme().Danger)
	} else {
		auto := tx("自动清理已关闭")
		if s.space.options.Enabled() {
			auto = tx("自动清理已开启")
		}
		spaceHint(c, txn("%d 个任务副本 · 文件大小 %s · %s", len(d.rows), formatBytes(total), auto))
		spaceHint(c, tx("合并状态相对工作区当前分支，推送状态按本机远端跟踪记录和任务基线计算。"))
		if s.space.lastRun != "" {
			spaceHint(c, s.space.lastRun)
		}
	}
	for _, row := range d.rows {
		if d.review && !d.selected[row.Ref] {
			continue
		}
		block := s.spaceBlock(row)
		ui.Column(c).Key("space:"+row.Info.Path).Gap(4).Padding(12).Background(pal.card).Border(1, pal.edge).Radius(radM).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if !d.review {
					on := d.selected[row.Ref]
					if toggle(c, &on).Label(fmt.Sprintf(tx("选择 %s"), row.Title)).Disabled(block != "" && !on).Changed() {
						if on {
							d.selected[row.Ref] = true
						} else {
							delete(d.selected, row.Ref)
						}
					}
				}
				ui.Text(c, row.Project+" / "+row.Title).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				ui.Text(c, formatBytes(row.Git.Bytes)).FontSize(13).FontWeight(600)
			})
			spaceHint(c, fmt.Sprintf(tx("%s · 最后活动 %s"), row.Info.Branch, row.Active.Local().Format("2006-01-02 15:04")))
			ui.Text(c, row.Info.Path).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
			ui.Text(c, spaceEvidence(row)).FontSize(12)
			if block != "" {
				ui.Text(c, fmt.Sprintf(tx("保留 · %s"), block)).FontSize(12).TextColor(c.Theme().Danger)
			} else if row.Automatic(s.space.options.SpaceRules, time.Now()) {
				tag(c, pal, tx("符合时间或合并规则，清理前将核实 PR"))
			}
		})
	}
}

func (s *Shell) spaceFooter(c *ui.Context, d *spaceSheet) {
	ui.Row(c).Padding(12, 20).Gap(8).AlignItems(ui.Center).Children(func() {
		if d.review {
			if button(c, btnSecondary, tx("返回选择")).Clicked() {
				d.review = false
			}
		} else {
			if button(c, btnSecondary, tx("刷新")).Clicked() {
				d.msg = ""
				s.scanSpace(d)
			}
			if button(c, btnSecondary, tx("选择干净且已合并")).Clicked() {
				d.selected = map[tasks.Ref]bool{}
				for _, row := range d.rows {
					if s.spaceBlock(row) == "" && row.Git.Merged && row.Git.Unpushed == 0 && !row.Git.Ignored && !row.Linked {
						d.selected[row.Ref] = true
					}
				}
			}
			if len(d.selected) > 0 && smallButton(c, btnGhost, tx("清空选择")).Clicked() {
				d.selected = map[tasks.Ref]bool{}
			}
		}
		ui.Spacer(c)
		var chosen []app.SpaceRow
		var bytes int64
		for _, row := range d.rows {
			if d.selected[row.Ref] {
				chosen = append(chosen, row)
				bytes += row.Git.Bytes
			}
		}
		spaceHint(c, txn("%d 项 · %s", len(chosen), formatBytes(bytes)))
		if !d.review {
			if usableButton(c, btnPrimary, tx("查看清理风险"), len(chosen) > 0).Clicked() {
				d.review = true
			}
		} else if usableButton(c, btnDanger, tx("确认永久清理"), len(chosen) > 0).Clicked() {
			d.busy = true
			s.cleanSpace(d, chosen)
		}
	})
}

func (s *Shell) drawSpaceRules(c *ui.Context, d *spaceSheet) {
	spaceHint(c, tx("开启后，一分钟后首次检查，之后每小时检查一次。满足任一规则即可清理。全部关闭即停用。"))
	for _, r := range []struct {
		label string
		on    *bool
		days  *string
	}{
		{"已合并且有新增提交", &d.merged, nil}, {"没有新增提交，且未活动天数达到", &d.unchanged, &d.days}, {"未活动天数达到", &d.inactive, &d.idle},
	} {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if toggle(c, r.on).Label(tx(r.label)).Changed() {
				d.review = false
			}
			ui.Text(c, tx(r.label)).FontSize(13)
			if r.days != nil {
				if ui.TextInput(c, r.days).Width(92).Label(fmt.Sprintf(tx("%s天数"), tx(r.label))).Disabled(!*r.on).Changed() {
					d.review = false
				}
				spaceHint(c, tx("天"))
			}
		})
	}
	spaceHint(c, tx("自动清理前会向仓库托管服务核实 PR。始终保留有开放 PR、无法核实 PR、最近一小时活动、正在使用、置顶、关联、状态不明、有忽略文件、有归档脚本、有未提交或未推送改动的副本。"))
	ui.Text(c, tx("授权后会自动删除符合条件的本机个人任务、会话快照、副本及已合并分支。未合并分支保留。")).FontSize(13).TextColor(c.Theme().Danger)
	label := tx("保存规则")
	if d.review {
		label = tx("确认授权自动清理")
	}
	if usableButton(c, btnPrimary, label, !s.space.saving).Clicked() {
		o := s.space.options
		o.SpaceRules = app.SpaceRules{Merged: d.merged}
		for _, r := range []struct {
			enabled bool
			value   string
			field   *int
		}{{d.unchanged, d.days, &o.UnchangedDays}, {d.inactive, d.idle, &o.InactiveDays}} {
			if r.enabled {
				n, e := strconv.Atoi(strings.TrimSpace(r.value))
				if e != nil || n < 1 || n > 3650 {
					d.msg = tx("请输入 1 到 3650 之间的整数天数")
					return
				}
				*r.field = n
			}
		}
		d.msg = ""
		if o.Enabled() && !d.review {
			d.review = true
			return
		}
		s.saveSpaceOptions(d, o, func() { s.openSpace(spaceDisk, tasks.Ref{}) })
	}
}

func (s *Shell) scheduleSpace(delay time.Duration) {
	if s.space.timer != nil {
		s.space.timer.Stop()
	}
	s.space.timer = time.AfterFunc(delay, func() {
		if s.quitting.Load() {
			return
		}
		s.post(func() {
			if !s.space.options.Enabled() || s.quitting.Load() {
				return
			}
			s.scheduleSpace(time.Hour)
			if s.space.sheet != nil || s.space.automatic || s.isRemote() {
				return
			}
			s.space.automatic = true
			go func() {
				rows, err := s.App.WorkspaceSpace(context.Background())
				s.post(func() {
					if err != nil || s.space.sheet != nil || s.isRemote() || s.quitting.Load() {
						s.space.automatic = false
						if err != nil {
							s.space.lastRun = tx("自动检查失败：") + describe(err)
						}
						return
					}
					var chosen []app.SpaceRow
					for _, row := range rows {
						if s.page == PageTasks && s.taskSel == "t:"+row.Ref.Workspace+"/"+row.Ref.ID {
							continue
						}
						if s.spaceBlock(row) == "" && row.Automatic(s.space.options.SpaceRules, time.Now()) {
							chosen = append(chosen, row)
						}
					}
					s.cleanSpace(nil, chosen)
				})
			}()
		})
	})
}

func (s *Shell) cleanSpace(d *spaceSheet, rows []app.SpaceRow) {
	if s.space.cleaning == nil {
		s.space.cleaning = map[tasks.Ref]bool{}
	}
	var approved []app.SpaceRow
	var notes []string
	for _, row := range rows {
		if why := s.spaceBlock(row); why != "" {
			notes = append(notes, row.Title+"："+why)
			continue
		}
		s.space.cleaning[row.Ref] = true
		approved = append(approved, row)
	}
	gen := s.saves.next()
	go func() {
		var cleaned []tasks.Ref
		for _, row := range approved {
			if s.quitting.Load() {
				break
			}
			ref := row.Ref
			// A project not opened since the start has its drafts on disk only.
			if d, err := s.App.Tasks.LoadComposer(ref.Workspace, ref.ID); err != nil || !d.Empty() {
				notes = append(notes, fmt.Sprintf(tx("%s：有未发送的草稿"), row.Title))
				continue
			}
			key := ref.Workspace + "\x00" + ref.ID
			var warning string
			s.stopServers(row.Info.Path)
			err := s.withCopyTrust(context.Background(), func() (err error) {
				warning, err = s.App.CleanSpaceWithSave(row, d == nil, func(del func() error) error {
					if s.quitting.Load() {
						return context.Canceled
					}
					return s.saves.remove([]string{draftKey(ref.Workspace, ref.ID), key, key + "\x00meta", key + "\x00placement"}, gen, del)
				})
				return err
			})
			if err != nil {
				notes = append(notes, row.Title+"："+describe(err))
				continue
			}
			cleaned = append(cleaned, ref)
			if warning != "" {
				notes = append(notes, warning)
			}
		}
		s.post(func() {
			for _, row := range approved {
				delete(s.space.cleaning, row.Ref)
			}
			s.withLocalState(func() {
				for _, ref := range cleaned {
					if v := s.views[ref.Workspace]; v != nil && v.tasks[ref.ID] != nil {
						s.removeTaskView(v, v.tasks[ref.ID])
					} else {
						list := s.index[ref.Workspace]
						for i, t := range list {
							if t.ID == ref.ID {
								s.index[ref.Workspace] = append(list[:i], list[i+1:]...)
								break
							}
						}
					}
					s.detachSpaceChildren(ref)
				}
			})
			summary := txn("已清理 %d 项", len(cleaned))
			if len(notes) > 0 {
				summary += " · " + strings.Join(notes, "\n")
			}
			if d == nil {
				s.space.automatic = false
				s.space.lastRun = fmt.Sprintf(tx("%s 自动检查 · %s"), time.Now().Format("01-02 15:04"), summary)
				if len(cleaned) > 0 {
					s.notice = s.space.lastRun
				}
			} else if s.space.sheet == d && d.open {
				d.msg = summary
				s.scanSpace(d)
			} else {
				s.notice = summary
			}
		})
	}()
}
