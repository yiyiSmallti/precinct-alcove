package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

type worktreeUI struct {
	copyForm    *copyForm
	copyReviews []*copyReview
}

type projectOptions struct {
	defaultBase string
	root        string
	auto        bool
	draft       app.WorktreeDraft
	imported    string
}

func (o *projectOptions) take() app.WorktreeDraft {
	d := o.draft
	o.draft = app.WorktreeDraft{}
	o.imported = ""
	return d
}

type copyForm struct {
	v                *wsView
	root             string
	defaults         app.WorktreeDefaults
	draft            app.WorktreeDraft
	link, token, err string
	busy             bool
	refs             []string
	checkouts        []worktree.Checkout
	source           forge.Reference
}

func (s *Shell) loadProjectOptions(v *wsView, root string) {
	v.wtOptions.root = root
	v.wtOptions.auto = true
	if s.App != nil {
		// The settings as shown: a change may still be on its way to the disk.
		def, err := s.App.WorktreeDefaultsUnder(root, s.settings.Git)
		if err == nil {
			v.wtOptions.auto, v.wtOptions.defaultBase = def.Auto, def.Base
		}
	}
}

func (s *Shell) worktreeMenu(m *ui.Menu, v *wsView) {
	if s.isRemote() || s.worktreeReason(v) != "" {
		return
	}
	if _, bot := s.draftBot(v); bot {
		return
	}
	label := tx("独立副本 · 已关闭")
	if v.wtOptions.auto {
		label = tx("独立副本 · 自动创建")
	}
	if m.Item(label).Chosen() {
		s.openCopyForm(v)
	}
}

func (s *Shell) worktreeHint(c *ui.Context, pal *palette, v *wsView) {
	if _, bot := s.draftBot(v); bot || s.isRemote() || s.worktreeReason(v) != "" {
		return
	}
	o := v.wtOptions
	link := forge.ReferenceLink(v.draft)
	if link != "" && link != o.imported {
		if smallButton(c, btnSecondary, tx("从 PR 或 Issue 导入")).Clicked() {
			s.openCopyForm(v)
		}
		return
	}
	if (!o.auto && !o.draft.Once) || o.draft == (app.WorktreeDraft{}) {
		return
	}
	label := tx("独立副本")
	if under := v.tasks[o.draft.Stack]; o.draft.Stack != "" && under != nil {
		label += fmt.Sprintf(tx(" · 叠在「%s」上"), clipRunes(taskTitle(under), 20))
	} else if o.draft.Base != "" {
		label += fmt.Sprintf(tx(" · 从 %s"), clipRunes(o.draft.Base, 20))
	}
	if o.draft.Branch != "" {
		label += " → " + clipRunes(o.draft.Branch, 20)
	}
	if o.draft.Sparse != "" {
		label += tx(" · 只检出部分目录")
	}
	if smallButton(c, btnGhost, label).Clicked() {
		s.openCopyForm(v)
	}
}

func (s *Shell) openCopyForm(v *wsView) {
	f := &copyForm{v: v, root: v.wtOptions.root, draft: v.wtOptions.draft, link: forge.ReferenceLink(v.draft), busy: true}
	s.copyForm = f
	go func() {
		def, err := s.App.WorktreeDefaults(f.root)
		refs, list, catErr := worktree.Catalog(f.root)
		s.post(func() {
			f.defaults, f.refs, f.checkouts, f.busy = def, refs, list, false
			if err != nil {
				f.err = describe(err)
			} else if catErr != nil {
				f.err = describe(catErr)
			}
		})
	}()
}

func (s *Shell) importCopySource(f *copyForm) {
	link, token := forge.ReferenceLink(f.link), strings.TrimSpace(f.token)
	f.token = ""
	if link == "" {
		f.err = tx("请粘贴当前仓库的 PR 或 Issue 链接")
		return
	}
	if f.source.Head != "" && f.draft.Base == f.source.Head {
		f.draft.Base = ""
	}
	f.source = forge.Reference{}
	f.busy, f.err = true, ""
	go func() {
		ref, err := s.App.ReadWorktreeLink(f.root, link, token)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			f.source = ref
			if ref.Head != "" {
				f.draft.Base = ref.Head
				f.draft.Once = !f.defaults.Auto
			}
		})
	}()
}

func (s *Shell) saveCopyForm(f *copyForm) {
	def, d := f.defaults, f.draft
	def.Base, def.Prefix = strings.TrimSpace(def.Base), strings.TrimSpace(def.Prefix)
	d.Base, d.Branch = strings.TrimSpace(d.Base), strings.TrimSpace(d.Branch)
	if def.Auto {
		d.Once = false
	}
	if !def.Auto && !d.Once {
		d = app.WorktreeDraft{}
	}
	f.busy, f.err = true, ""
	go func() {
		err := s.App.SaveWorktreeDefaults(f.root, def, d)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			for _, v := range s.views {
				if v.wtOptions.root == f.root {
					v.wtOptions.auto, v.wtOptions.defaultBase = def.Auto, def.Base
				}
			}
			if s.copyForm != f || s.isRemote() {
				return
			}
			v := f.v
			v.wtOptions.auto, v.wtOptions.draft, v.wtOptions.defaultBase = def.Auto, d, def.Base
			if r := f.source; r.URL != "" {
				text := strings.TrimSpace(strings.Replace(v.draft, r.URL, "", 1))
				parts := []string{r.Title, r.URL}
				if text != "" {
					parts = append(parts, text)
				}
				if r.Body != "" {
					parts = append(parts, r.Body)
				}
				setDraft(&v.draft, strings.Join(parts, "\n\n"))
				v.wtOptions.imported = r.URL
			}
			s.copyForm = nil
		})
	}()
}

func (s *Shell) worktreeDialog(c *ui.Context, pal *palette) {
	if len(s.copyReviews) > 0 {
		s.copyReviewDialog(c, pal, s.copyReviews[0])
		return
	}
	f := s.copyForm
	if f == nil {
		return
	}
	open := !s.isRemote()
	t := c.Theme()
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("copy-options").Width(560).MaxWidthPercent(92).MaxHeightPercent(88).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip()
		ui.Row(c).Padding(16, 20, 12).AlignItems(ui.Center).Children(func() {
			heading(c, tx("独立副本"), headingCard)
			ui.Spacer(c)
			ui.Text(c, tx("新任务自动创建")).FontSize(13).Margin(0, 8, 0, 0)
			toggle(c, &f.defaults.Auto).Label(tx("自动创建独立副本")).Disabled(f.busy)
		})
		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 20, 16).Gap(8).Children(func() {
				hint := func(text string) { ui.Text(c, text).FontSize(12).TextColor(t.TextMuted) }
				field := func(label, ph string, value *string) {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).FontSize(13).Width(104)
						textField(c, pal, value, btnM, !f.busy).Label(label).Placeholder(ph).Grow(1).MinWidth(0)
					})
				}
				hint(f.root)
				if !f.defaults.Auto {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &f.draft.Once).Label(tx("仅本次创建独立副本")).Disabled(f.busy)
						ui.Text(c, tx("仅本次创建独立副本")).FontSize(13)
					})
				}
				if f.defaults.Auto || f.draft.Once {
					heading(c, tx("本次任务"), headingCard)
					field(tx("基线"), tx("分支或提交，留空使用项目默认值"), &f.draft.Base)
					ui.Row(c).Gap(8).Wrap().Children(func() {
						if len(f.refs) > 0 {
							smallButton(c, btnSecondary, tx("选择已有分支")).Disabled(f.busy).PopoverMenuButton(func(m *ui.Menu) {
								for _, ref := range f.refs {
									if m.Item(ref).Radio(f.draft.Base == ref).Chosen() {
										f.draft.Base = ref
									}
								}
							})
						}
						if under := stackable(f.v); len(under) > 0 {
							smallButton(c, btnSecondary, tx("叠在任务上")).Disabled(f.busy).PopoverMenuButton(func(m *ui.Menu) {
								for _, t := range under {
									if m.Item(taskTitle(t) + " · " + t.meta.Worktree.Branch).Radio(f.draft.Stack == t.meta.ID).Chosen() {
										f.draft.Base, f.draft.Stack = t.meta.Worktree.Branch, t.meta.ID
									}
								}
							})
						}
					})
					// A base typed over the stacked task's branch stands on nothing.
					if under := f.v.tasks[f.draft.Stack]; f.draft.Stack != "" && (under == nil || under.meta.Worktree == nil || strings.TrimSpace(f.draft.Base) != under.meta.Worktree.Branch) {
						f.draft.Stack = ""
					}
					if under := f.v.tasks[f.draft.Stack]; under != nil {
						hint(fmt.Sprintf(tx("叠在「%s」上：从它的分支开始，开 PR 时目标分支用它的分支；它合并后可以一键改回。"), clipRunes(taskTitle(under), 40)))
					}
					field(tx("新分支"), tx("留空自动命名，手填时不加前缀"), &f.draft.Branch)
					sparse := tx("相对目录，用逗号分隔，留空完整检出")
					if strings.TrimSpace(s.settings.Git.Sparse) != "" {
						sparse = tx("留空用设置里的默认目录，填 / 完整检出")
					}
					field(tx("只检出部分目录"), sparse, &f.draft.Sparse)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &f.draft.SkipSetup).Label(tx("跳过项目配置")).Disabled(f.busy)
						ui.Text(c, tx("跳过项目脚本、共享目录和复制规则")).FontSize(13)
					})
					heading(c, tx("项目默认值"), headingCard)
					field(tx("默认基线"), tx("留空使用 HEAD"), &f.defaults.Base)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						toggle(c, &f.defaults.GitUser).Label(tx("使用 Git 用户名")).Disabled(f.busy)
						ui.Text(c, tx("用 Git 用户名作为分支前缀")).FontSize(13)
					})
					if !f.defaults.GitUser {
						field(tx("分支前缀"), tx("例如 team/，留空不加前缀"), &f.defaults.Prefix)
					}
				} else {
					hint(tx("新任务将直接在工作区目录中运行。"))
				}
				heading(c, tx("从链接导入"), headingCard)
				field(tx("PR 或 Issue"), tx("当前仓库的链接"), &f.link)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					textField(c, pal, &f.token, btnM, !f.busy).Label(tx("仓库访问令牌")).Password().Placeholder(tx("可选访问令牌，读取成功后存入凭据库")).Grow(1).MinWidth(0)
					if smallButton(c, btnSecondary, tx("读取链接")).Disabled(f.busy || f.link == "").Clicked() {
						s.importCopySource(f)
					}
				})
				if f.source.URL != "" && forge.ReferenceLink(f.link) != f.source.URL {
					if f.source.Head != "" && f.draft.Base == f.source.Head {
						f.draft.Base = ""
					}
					f.source = forge.Reference{}
				}
				if f.source.URL != "" {
					ui.Text(c, f.source.Title).FontSize(13).FontWeight(600)
					hint(clipRunes(f.source.Body, 240))
					hint(tx("应用后会填入标题和正文。发送前请检查外部内容。"))
				}
				if len(f.checkouts) > 0 {
					heading(c, tx("仓库的其他副本"), headingCard)
					for _, item := range f.checkouts {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							label := item.Branch
							if label == "" {
								label = tx("分离状态")
							}
							ui.Column(c).MinWidth(0).Grow(1).Children(func() {
								ui.Text(c, label+" · "+clipRunes(item.Head, 10)).FontSize(13)
								ui.Text(c, item.Path).FontSize(12).TextColor(t.TextMuted).Selectable()
							})
							if smallButton(c, btnGhost, tx("从此提交开始")).Disabled(f.busy || !f.defaults.Auto && !f.draft.Once).Clicked() {
								f.draft.Base = item.Head
							}
						})
					}
				}
			})
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(12, 20).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12).TextColor(t.Danger).MinWidth(0).Grow(1)
			} else if f.busy {
				ui.Text(c, tx("处理中…")).FontSize(12).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			if button(c, btnGhost, tx("取消")).Clicked() {
				open = false
			}
			if button(c, btnPrimary, tx("应用")).Disabled(f.busy).Clicked() {
				s.saveCopyForm(f)
			}
		})
	})
	if !open {
		f.token = ""
		s.copyForm = nil
	}
}

type copyReview struct {
	review *app.WorktreeReview
	answer chan bool
}

// Neither the global task write lock nor a repository lock is held while
// waiting for a local decision. Multiple simultaneous tasks queue dialogs.
func (s *Shell) withCopyTrust(ctx context.Context, run func() error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := run()
		var review *app.WorktreeReview
		if !errors.As(err, &review) {
			return err
		}
		defer s.App.EndWorktreeReview(review)
		if err := s.askCopyTrust(ctx, review); err != nil {
			return err
		}
	}
}

func (s *Shell) askCopyTrust(ctx context.Context, review *app.WorktreeReview) error {
	ask := &copyReview{review: review, answer: make(chan bool, 1)}
	s.now(func() { s.copyReviews = append(s.copyReviews, ask) })
	defer s.now(func() {
		for i, r := range s.copyReviews {
			if r == ask {
				s.copyReviews = append(s.copyReviews[:i], s.copyReviews[i+1:]...)
				break
			}
		}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ok := <-ask.answer:
		if !ok {
			return errors.New("已取消，项目配置未获信任")
		}
	case <-time.After(5 * time.Minute):
		return errors.New("项目配置确认已超时")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.App.TrustWorktree(review)
}

func (s *Shell) prepareDesktopCopy(ctx context.Context, w *workspace.Workspace, id string, d app.WorktreeDraft) (info *worktree.Info, err error) {
	err = s.withCopyTrust(ctx, func() error {
		var e error
		info, e = s.App.PrepareDesktopWorktreeContext(ctx, w, id, d)
		return e
	})
	return
}

func (s *Shell) removeReviewed(keys []string, gen uint64, w *workspace.Workspace, m *tasks.Task, discard bool) error {
	if m.Worktree != nil {
		s.stopServers(m.Worktree.Path)
	}
	return s.withCopyTrust(context.Background(), func() error {
		return s.saves.remove(keys, gen, func() error { return s.App.DeleteTask(w, m, discard) })
	})
}

func (s *Shell) copyReviewDialog(c *ui.Context, pal *palette, ask *copyReview) {
	r := ask.review
	open, accept := !s.isRemote(), false
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("project-trust").Width(560).MaxWidthPercent(92).MaxHeightPercent(80).Radius(radL).Background(pal.content).Border(1, pal.hairline).Clip()
		ui.Column(c).Gap(8).Padding(16, 20).Shrink(1).Children(func() {
			heading(c, tx("信任这个仓库的项目配置？"), headingCard)
			ui.Text(c, r.Root).FontSize(13).Selectable()
			action := tx("创建副本")
			if r.Archive {
				action = tx("移除副本并删除任务分支")
			}
			if r.Base != "" {
				action += " · " + r.Base
			}
			ui.Text(c, action).FontSize(13)
			ui.Text(c, tx("脚本以你的身份在本机执行，可能运行副本中的代码，并访问文件、网络和共享目录。请检查配置和对应提交。归档前还请检查副本中的本地改动。")).FontSize(13).TextColor(c.Theme().Danger)
			ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() { ui.Text(c, r.Preview).FontSize(13).Selectable() })
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				if button(c, btnSecondary, tx("取消")).Clicked() {
					open = false
				}
				if button(c, btnPrimary, tx("信任并继续")).Clicked() {
					open, accept = false, true
				}
			})
		})
	})
	if !open {
		s.copyReviews = s.copyReviews[1:]
		ask.answer <- accept
	}
}

// stackable are the tasks of v a new task can stand on: those with a copy
// on a branch of their own, the newest first.
func stackable(v *wsView) []*taskView {
	var out []*taskView
	for _, t := range v.tasks {
		if t.meta.Worktree != nil && t.meta.Worktree.Branch != "" && t.meta.HandedTo == "" {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *taskView) int { return b.meta.CreatedAt.Compare(a.meta.CreatedAt) })
	return out
}
