package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type spaceUI struct {
	options   app.SpaceOptions
	sheet     *spaceSheet
	cleaning  map[tasks.Ref]bool
	automatic bool
	timer     *time.Timer
	saving    bool
	lastRun   string
}

type spaceSheet struct {
	discard, approved, never     bool
	open, busy, review           bool
	page, msg                    string
	task                         tasks.Ref
	source, parent, name, search string
	rows                         []app.SpaceRow
	selected                     map[tasks.Ref]bool
	repos                        []spaceRepo
	expanded                     map[string]bool
	edit                         app.SpaceStatus
	merged, unchanged, inactive  bool
	days, idle                   string
}

const (
	spaceDisk   = "工作区空间"
	spaceRules  = "自动清理"
	spaceStatus = "任务状态"
	spaceNew    = "新建项目"
	spaceClone  = "克隆仓库"
	spaceRepos  = "关联仓库与改动"
	spaceParent = "设置父任务"
	spaceSleep  = "休眠任务"
	spaceRemove = "移除任务前检查"
)

func (s *Shell) loadSpace() {
	o, err := s.App.SpaceOptions()
	s.post(func() {
		s.space.options = o
		if err != nil {
			s.notice = tx("工作区管理设置读取失败：") + describe(err)
		}
		if o.Enabled() {
			s.scheduleSpace(time.Minute)
		}
	})
}

func (s *Shell) spaceEntry(c *ui.Context) {
	if s.isRemote() {
		return
	}
	ui.Row(c).Gap(8).Padding(4, 20, 12).Children(func() {
		for _, page := range []string{spaceDisk, spaceStatus, spaceNew, spaceClone} {
			if smallButton(c, btnSecondary, tx(page)).Clicked() {
				s.openSpace(page, tasks.Ref{})
			}
		}
	})
}

func (s *Shell) openSpace(page string, ref tasks.Ref) {
	if s.isRemote() {
		return
	}
	if len(s.space.options.Columns) == 0 {
		s.space.options = app.DefaultSpaceOptions()
	}
	s.foldersOpen = false
	d := &spaceSheet{open: true, page: page, task: ref, expanded: map[string]bool{}}
	s.space.sheet = d
	switch page {
	case spaceNew, spaceClone:
		if w := s.find(s.curWS); w != nil && w.ID != s.scratchID {
			d.parent = filepath.Dir(w.Dir)
		}
	case spaceDisk:
		s.scanSpace(d)
	case spaceRules:
		r := s.space.options.SpaceRules
		d.merged, d.unchanged, d.inactive = r.Merged, r.UnchangedDays > 0, r.InactiveDays > 0
		d.days = strconv.Itoa(max(r.UnchangedDays, 1))
		d.idle = "30"
		if d.inactive {
			d.idle = strconv.Itoa(r.InactiveDays)
		}
	case spaceRepos:
		s.readSpaceRepos(d)
	}
}

func (s *Shell) spaceDialog(c *ui.Context, pal *palette) {
	d := s.space.sheet
	if d == nil {
		return
	}
	if !d.open || s.isRemote() {
		s.space.sheet = nil
		return
	}
	ui.DialogBase(c, &d.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("workspace-space:"+d.page).Width(820).MaxWidthPercent(94).MaxHeightPercent(86).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip()
		ui.Row(c).Gap(8).Padding(12, 20).AlignItems(ui.Center).Children(func() {
			heading(c, tx(d.page), headingCard)
			if d.busy {
				ui.Spinner(c).Size(16, 16).TextColor(pal.running)
			}
			ui.Spacer(c)
			if d.page == spaceDisk && !d.busy && !d.review {
				if button(c, btnSecondary, tx(spaceRules)).Clicked() {
					s.openSpace(spaceRules, tasks.Ref{})
				}
			}
			if d.page == spaceRules && button(c, btnSecondary, tx("返回空间")).Clicked() {
				s.openSpace(spaceDisk, tasks.Ref{})
			}
			if iconButton(c, pal, icClose, tx("关闭工作区管理"), false).Clicked() {
				d.open = false
			}
		})
		if d.msg != "" {
			ui.Text(c, d.msg).FontSize(12).TextColor(c.Theme().Danger).Padding(4, 20).Selectable()
		}
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(4, 20, 16).Gap(12).Children(func() {
				switch d.page {
				case spaceDisk:
					s.drawSpace(c, pal, d)
				case spaceRules:
					s.drawSpaceRules(c, d)
				case spaceNew, spaceClone:
					s.drawSpaceProject(c, d)
				case spaceStatus:
					s.drawSpaceStatus(c, pal, d)
				case spaceRepos:
					s.drawSpaceRepos(c, pal, d)
				case spaceParent:
					s.drawSpaceParents(c, d)
				case spaceRemoveWorkspace:
					s.drawWorkspaceRemoval(c, d)
				case spaceRemove:
					s.drawSpaceRemoval(c, d)
				case spaceSleep:
					s.drawSpaceSleep(c, d)
				}
			})
		})
		if d.page == spaceDisk && !d.busy {
			s.spaceFooter(c, d)
		}
	})
}

func spaceHint(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
}

func (s *Shell) drawSpaceProject(c *ui.Context, d *spaceSheet) {
	clone := d.page == spaceClone
	if clone {
		spaceHint(c, tx("使用本机 Git 的访问权限。请勿在地址中填写密码或令牌。"))
		ui.TextInput(c, &d.source).Placeholder(tx("HTTPS、SSH 仓库地址或本机绝对路径")).Label(tx("仓库地址")).Disabled(d.busy)
	} else {
		spaceHint(c, tx("将在新目录初始化 Git 仓库并创建首个空提交。"))
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c, &d.parent).Placeholder(tx("父目录的绝对路径")).Label(tx("项目父目录")).Grow(1).MinWidth(0).Disabled(d.busy)
		if s.PickFolder != nil && usableButton(c, btnSecondary, tx("选择父目录"), !d.busy).Clicked() {
			pick := s.PickFolder
			go func() {
				path, err := pick()
				s.post(func() {
					if err != nil {
						d.msg = describe(err)
					} else if path != "" {
						d.parent = path
					}
				})
			}()
		}
	})
	source := strings.TrimSpace(d.source)
	name := strings.TrimSpace(d.name)
	hint := tx("项目名称")
	if clone && source != "" {
		hint = strings.TrimSuffix(filepath.Base(strings.TrimRight(source, "/\\")), ".git")
		if name == "" {
			name = hint
		}
	}
	ui.TextInput(c, &d.name).Placeholder(hint).Label(tx("项目名称")).Disabled(d.busy)
	parent := strings.TrimSpace(d.parent)
	openLabel := tx("新建项目并打开")
	if clone {
		openLabel = tx("克隆仓库并打开")
	}
	spaceHint(c, tx("目标目录  ")+filepath.Join(parent, name))
	if usableButton(c, btnPrimary, openLabel, !d.busy && name != "" && parent != "" && (!clone || source != "")).Clicked() {
		d.busy, d.msg = true, ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			dir, err := worktree.CreateProject(ctx, parent, name, source)
			var created *workspace.Workspace
			if err == nil {
				w, e := s.App.CreateWorkspace(ctx, "", dir)
				if e != nil {
					err = fmt.Errorf("已创建 %s，添加工作区失败：%w", dir, e)
				} else {
					created = w
				}
			}
			s.post(func() {
				d.busy = false
				if err != nil {
					d.msg = describe(err)
					if s.space.sheet != d || !d.open {
						s.notice = d.msg
					}
					return
				}
				s.acceptSpaceProject(d, *created)
			})
		}()
	}
}

func (s *Shell) saveSpaceOptions(d *spaceSheet, o app.SpaceOptions, done func()) {
	if s.space.saving {
		return
	}
	s.space.saving = true
	go func() {
		err := s.App.SaveSpaceOptions(o)
		s.post(func() {
			s.space.saving = false
			if err != nil {
				d.msg = describe(err)
				return
			}
			start := !s.space.options.Enabled() && o.Enabled()
			s.space.options = o
			if start {
				s.scheduleSpace(time.Minute)
			}
			d.msg = ""
			if s.space.sheet == d && d.open {
				done()
			}
		})
	}()
}

// A clone may finish long after its dialog or even its device was left.
func (s *Shell) acceptSpaceProject(d *spaceSheet, w workspace.Workspace) {
	s.withLocalState(func() {
		if s.find(w.ID) == nil && !s.hiddenWS[w.ID] {
			s.workspaces = append(s.workspaces, w)
		}
	})
	if s.space.sheet == d && d.open && !s.isRemote() {
		d.open = false
		s.openPersonalWorkspace(w.ID)
	}
}
