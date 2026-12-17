package shell

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
)

type gitReview struct {
	ws, dir, task string
	wt            *worktree.Info
	state         *worktree.ConflictState
	file          worktree.ConflictFile
	text          string
	at            int
	busy          bool
	cancel        context.CancelFunc
	preview       *gitActionPreview
	err, note     string
	confirm       dangerConfirm
	action        string
	inputs        map[string]*app.GitInput
}

func (s *Shell) gitMenu(m *ui.Menu, v *wsView, t *taskView) {
	if s.isRemote() || v.ws.OwnerName() != workspace.Personal {
		return
	}
	if m.Item("Git 冲突与 AI 动作").Chosen() {
		s.openGitReview(v, t, "")
	}
}

func (s *Shell) openGitReview(v *wsView, t *taskView, action string) {
	if v == nil || s.isRemote() || v.ws.OwnerName() != workspace.Personal {
		return
	}
	if old := s.gitReview; old != nil && (old.busy || old.dirty()) {
		return
	}
	g := &gitReview{ws: v.ws.ID, dir: v.ws.Dir, action: action, inputs: map[string]*app.GitInput{}}
	if t != nil {
		g.task, g.wt = t.meta.ID, t.meta.Worktree
	}
	s.gitReview = g
	s.refreshGit(g, nil)
}

func (s *Shell) reviewMergeError(ws, task string, err error) bool {
	var ce *worktree.ConflictError
	var failed *worktree.CommitError
	if s.isRemote() || (!errors.As(err, &ce) && !errors.As(err, &failed)) {
		return false
	}
	v := s.view(ws)
	if v == nil || v.ws.OwnerName() != workspace.Personal || s.gitReview != nil {
		return false
	}
	if failed != nil {
		tk := v.tasks[task]
		if tk == nil || tk.meta.Worktree == nil {
			return false
		}
		s.openGitReview(v, tk, "fixCommitFailure")
		s.gitReview.inputs["fixCommitFailure"] = &app.GitInput{Details: netproxy.Redact(err.Error())}
		return true
	}
	s.openGitReview(v, nil, "")
	return true
}

func (g *gitReview) dirty() bool { return g.file.Text != g.text }

func (g *gitReview) selectFile(f worktree.ConflictFile) {
	g.file, g.text, g.at = f, f.Text, 0
	g.confirm.close()
}

// A failed continue may itself have stopped on the next rebase commit.
// Always inspect Git again after an operation, preserving unsaved edits
// when staging was refused.
func (s *Shell) refreshGit(g *gitReview, change func(context.Context) error) {
	if g.busy {
		return
	}
	g.busy, g.err, g.note = true, "", ""
	g.confirm.close()
	ctx, cancel := context.WithCancel(context.Background())
	if change != nil {
		g.cancel = cancel
	}
	dir, wt := g.dir, g.wt
	go func() {
		defer cancel()
		var mutation error
		if change != nil {
			if mutation = s.App.CheckGitTarget(g.ws, dir, wt); mutation == nil {
				mutation = change(ctx)
			}
		}
		state, err := worktree.InspectConflicts(dir, wt)
		var file worktree.ConflictFile
		if err == nil && len(state.Files) > 0 {
			file, err = state.Load(state.Files[0].Path)
		}
		s.post(func() {
			if s.gitReview != g {
				return
			}
			g.busy, g.cancel = false, nil
			if mutation != nil {
				g.err = mutation.Error()
				if g.dirty() {
					return
				}
			} else if change != nil {
				g.note = "已更新 Git 状态"
			}
			g.state = state
			g.selectFile(file)
			if err != nil {
				g.err = err.Error()
			}
		})
	}()
}

func (s *Shell) loadConflict(g *gitReview, path string) {
	g.busy, g.err = true, ""
	state := g.state
	go func() {
		file, err := state.Load(path)
		s.post(func() {
			g.busy = false
			if err != nil {
				g.err = err.Error()
				return
			}
			g.selectFile(file)
		})
	}()
}

func (s *Shell) gitOverlay(c *ui.Context, pal *palette, g *gitReview) {
	pageHeader(c, pal, head{mark: func() { headIcon(c, icBranch) }, title: "Git 冲突与 AI 动作", actions: func() {
		if g.busy {
			ui.Spinner(c).Size(13, 13).TextColor(pal.running)
		}
		if g.cancel != nil && smallButton(c, btnSecondary, "取消 Git 操作").Clicked() {
			g.cancel()
		}
		if usableButton(c, btnSecondary, "刷新", !g.busy && !g.dirty() && g.preview == nil).Clicked() {
			s.refreshGit(g, nil)
		}
		if iconButton(c, pal, icClose, "关闭", false).Clicked() {
			if !g.dirty() {
				if g.cancel != nil {
					g.cancel()
				}
				s.gitReview = nil
			} else {
				g.err = "请先保存或放弃编辑"
			}
		}
	}})
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(16, 20, 24).Gap(12).Children(func() {
			if g.err != "" {
				ui.Text(c, g.err).FontSize(12).TextColor(c.Theme().Danger).Selectable()
			}
			if g.note != "" {
				ui.Text(c, g.note).FontSize(12).TextColor(pal.done)
			}
			if g.preview != nil {
				s.gitPromptPreview(c, pal, g)
				return
			}
			st := g.state
			if st == nil {
				return
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				tag(c, pal, st.Branch)
				where := "工作区"
				if g.wt != nil {
					where = "独立副本"
				}
				ui.Text(c, where+" · "+st.Root).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(st.Root)
				if g.task != "" && !g.dirty() {
					target := "切到工作区"
					if g.wt == nil {
						target = "切到独立副本"
					}
					if v := s.view(g.ws); v != nil && v.tasks[g.task] != nil && v.tasks[g.task].meta.Worktree != nil && smallUsableButton(c, btnSecondary, target, !g.busy).Clicked() {
						if g.wt == nil {
							g.wt = v.tasks[g.task].meta.Worktree
						} else {
							g.wt = nil
						}
						g.inputs = map[string]*app.GitInput{}
						g.state = nil
						s.refreshGit(g, nil)
					}
				}
			})
			if g.busy {
				return
			}
			if st.Operation != "" || len(st.Files) > 0 {
				s.gitOperationBar(c, pal, g)
			} else {
				ui.Text(c, "没有待处理的 Git 冲突").FontSize(13).TextColor(pal.subtle)
			}
			if g.action != "" || len(st.Files) == 0 {
				s.gitActionForm(c, pal, g)
			}
			if len(st.Files) > 0 {
				s.conflictEditor(c, pal, g)
			}
		})
	})
}

func (s *Shell) gitOperationBar(c *ui.Context, pal *palette, g *gitReview) {
	st := g.state
	op := map[string]string{"merge": "合并", "rebase": "变基", "cherry-pick": "拣选"}[st.Operation]
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		label := "文件冲突"
		if op != "" {
			label = op
		}
		tag(c, pal, fmt.Sprintf("%s · %d 个文件待解决", label, len(st.Files)))
		if smallUsableButton(c, btnSecondary, "交给 Agent 解决", !g.dirty()).Clicked() {
			g.action = "resolveConflicts"
		}
		if op != "" {
			if smallUsableButton(c, btnPrimary, "继续"+op, len(st.Files) == 0).Clicked() {
				st.Config = s.settings.Project(g.ws).GitConfig()
				s.refreshGit(g, func(ctx context.Context) error { return st.FinishContext(ctx, false) })
			}
			label := "中止" + op
			if g.confirm.waiting("abort") {
				label = "确认中止并丢弃解决结果"
				if st.Operation == "rebase" {
					label = "确认中止并丢弃暂存和冲突改动"
				}
			}
			if removalButtonIf(c, label, !g.dirty()).Clicked() && g.confirm.press("abort") {
				s.refreshGit(g, func(ctx context.Context) error { return st.FinishContext(ctx, true) })
			}
		}
	})
	if st.Operation == "rebase" {
		ui.Text(c, "变基时，「我的」是当前基线，「对方」是正在重放的提交。").FontSize(12).TextColor(pal.subtle)
	}
}

func (s *Shell) conflictEditor(c *ui.Context, pal *palette, g *gitReview) {
	st, f := g.state, g.file
	ui.Row(c).Wrap().Gap(4).Children(func() {
		for _, entry := range st.Files {
			level := btnGhost
			if entry.Path == f.Path {
				level = btnSecondary
			}
			if smallUsableButton(c, level, entry.Path, !g.dirty()).Key(entry.Path).Tooltip(entry.Path).Clicked() {
				s.loadConflict(g, entry.Path)
			}
		}
	})
	if f.Path == "" || g.busy {
		return
	}
	cardBox(c, pal, cardPlain).Key(f.Path).Gap(8).Padding(12).Children(func() {
		ui.Text(c, f.Path).FontWeight(600).FontSize(13).Selectable()
		if f.Reason != "" {
			ui.Text(c, f.Reason).FontSize(12).TextColor(pal.subtle)
		}
		if f.Special() {
			return
		}
		if f.Reason != "" || !f.Mine || !f.Theirs {
			ui.Row(c).Gap(8).Wrap().Children(func() {
				for _, choice := range []struct {
					side, label string
					exists      bool
				}{{"ours", "用我的", f.Mine}, {"theirs", "用对方", f.Theirs}} {
					label := choice.label + "（整份）"
					if !choice.exists {
						label = choice.label + "（删除文件）"
					}
					if g.confirm.waiting(choice.side) {
						label = "确认" + label
					}
					if removalButtonIf(c, label, !g.dirty()).Clicked() && g.confirm.press(choice.side) {
						s.refreshGit(g, func(ctx context.Context) error { return st.ResolveContext(ctx, f, "", choice.side) })
					}
				}
			})
			if f.Reason != "" {
				return
			}
		}
		blocks, markers := f.Blocks(g.text)
		if len(blocks) > 0 {
			g.at = min(g.at, len(blocks)-1)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if smallUsableButton(c, btnGhost, "上一处", g.at > 0).Clicked() {
					g.at--
				}
				if smallUsableButton(c, btnGhost, "下一处", g.at+1 < len(blocks)).Clicked() {
					g.at++
				}
				ui.Text(c, fmt.Sprintf("第 %d/%d 处 · 第 %d 行", g.at+1, len(blocks), blocks[g.at].Line)).FontSize(12).TextColor(pal.subtle)
			})
			b := blocks[g.at]
			for _, part := range []struct{ label, value string }{{"我的", b.Mine}, {"共同基线", b.Base}, {"对方", b.Theirs}} {
				if part.label == "共同基线" && part.value == "" {
					continue
				}
				value := part.value
				if value == "" {
					value = "（空）"
				}
				ui.Text(c, part.label).FontSize(12).TextColor(pal.subtle)
				ui.Text(c, value).Font(pal.mono).FontSize(12).Selectable()
			}
			ui.Row(c).Gap(8).Wrap().Children(func() {
				for _, choice := range []struct{ label, value string }{{"用我的", b.Mine}, {"用对方", b.Theirs}, {"都要", b.Mine + b.Theirs}} {
					if smallButton(c, btnSecondary, choice.label).Clicked() {
						g.text = g.text[:b.Start] + choice.value + g.text[b.End:]
						g.confirm.close()
					}
				}
			})
		} else if markers {
			ui.Text(c, "仍有未配对的冲突标记，请手动修正").FontSize(12).TextColor(c.Theme().Danger)
		}
		ui.Text(c, "编辑合并结果").FontSize(12).TextColor(pal.subtle)
		if areaField(c, pal, &g.text, btnM, true).Label("编辑合并结果").Font(pal.mono).Lines(5, 16).Changed() {
			g.confirm.close()
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			if usableButton(c, btnPrimary, "保存并暂存", !markers).Clicked() {
				result := g.text
				s.refreshGit(g, func(ctx context.Context) error { return st.ResolveContext(ctx, f, result, "") })
			}
			if g.dirty() {
				label := "放弃编辑"
				if g.confirm.waiting("revert") {
					label = "确认放弃编辑"
				}
				if removalButton(c, label).Clicked() && g.confirm.press("revert") {
					g.selectFile(f)
					g.err = ""
				}
			}
		})
	})
}
