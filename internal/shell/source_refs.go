package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/gitops"
)

func (p *sourcePanel) remote(c *ui.Context) {
	r := p.repo
	if len(r.Remotes) == 0 {
		return
	}
	ui.Row(c).Gap(4).Children(func() {
		if smallButton(c, btnGhost, tx("抓取")).Tooltip(tx("抓取所有远程仓库并清理过期跟踪引用")).Clicked() {
			p.request(gitops.Request{Action: gitops.Fetch})
		}
		if r.Branch == "" || r.Head == "" {
			return
		}
		if r.Upstream != "" {
			if smallButton(c, btnGhost, tx("拉取")).Tooltip(r.Upstream).Clicked() {
				p.request(gitops.Request{Action: gitops.Pull})
			}
		}
		if target := r.PushTarget(); r.Upstream != "" && target != "" {
			if smallButton(c, btnGhost, tx("推送")).Tooltip(target).Clicked() {
				p.request(gitops.Request{Action: gitops.Push})
			}
			if smallButton(c, btnGhost, tx("同步")).Tooltip(fmt.Sprintf(tx("先拉取，再推送至 %s"), target)).Clicked() {
				p.request(gitops.Request{Action: gitops.Sync})
			}
			smallButton(c, btnGhost, tx("更多")).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(fmt.Sprintf(tx("强推到 %s（带租约）"), target)).Chosen() {
					p.request(gitops.Request{Action: gitops.ForcePush})
				}
			})
		} else {
			smallButton(c, btnSecondary, tx("发布分支")).PopoverMenuButton(func(m *ui.Menu) {
				for _, remote := range r.Remotes {
					if m.Item(fmt.Sprintf(tx("发布到 %s"), remote+"/"+r.Branch)).Chosen() {
						p.request(gitops.Request{Action: gitops.Publish, Name: remote})
					}
				}
			})
		}
	})
}

func (p *sourcePanel) branches(c *ui.Context, pal *palette) {
	if p.managed[p.rename] {
		p.rename, p.branch = "", ""
	}
	r := p.repo
	edit := !p.readOnly && r.Operation == ""
	if edit {
		title := tx("新建并切换")
		if p.rename != "" {
			ui.Text(c, fmt.Sprintf(tx("重命名 %s"), p.rename)).FontSize(12)
			title = tx("重命名")
		}
		textField(c, pal, &p.branch, btnS, true).Label(tx("分支名称")).Placeholder(tx("输入新分支名"))
		ui.Row(c).Gap(4).Children(func() {
			if smallUsableButton(c, btnSecondary, title, strings.TrimSpace(p.branch) != "" && p.branch != p.rename).Clicked() {
				a := gitops.Create
				if p.rename != "" {
					a = gitops.Rename
				}
				p.request(gitops.Request{Action: a, Name: p.rename, NewName: p.branch})
			}
			if p.rename != "" && smallButton(c, btnGhost, tx("取消")).Clicked() {
				p.rename, p.branch = "", ""
			}
			if len(r.Remotes) > 0 && smallButton(c, btnGhost, tx("抓取")).Clicked() {
				p.request(gitops.Request{Action: gitops.Fetch})
			}
		})
	}
	textField(c, pal, &p.filter, btnS, true).Label(tx("筛选分支")).Placeholder(tx("筛选本地和远程分支"))
	for _, group := range []struct {
		label  string
		names  []string
		remote bool
	}{{"本地分支", r.Branches, false}, {"远程分支", r.RemoteBranches, true}} {
		if len(group.names) == 0 {
			continue
		}
		ui.Text(c, tx(group.label)).FontSize(12).FontWeight(600).TextColor(pal.subtle)
		n := 0
		for _, name := range group.names {
			if !strings.Contains(strings.ToLower(name), strings.ToLower(p.filter)) {
				continue
			}
			n++
			if n > 100+p.more[group.label] {
				if smallButton(c, btnGhost, tx("显示更多分支")).Clicked() {
					p.more[group.label] += 100
				}
				break
			}
			ui.Row(c).Key(group.label + name).Gap(4).AlignItems(ui.Center).Children(func() {
				current := !group.remote && name == r.Branch
				if current {
					ui.Icon(c, icBranch).Size(14, 14).TextColor(c.Theme().Accent)
				}
				sourceText(c, name)
				if !edit {
					return
				}
				if group.remote {
					if smallButton(c, btnGhost, tx("跟踪")).Tooltip(tx("创建本地跟踪分支并切换")).Label(fmt.Sprintf(tx("跟踪 %s"), name)).Clicked() {
						p.request(gitops.Request{Action: gitops.Track, Name: name})
					}
					if r.Branch != "" && smallButton(c, btnGhost, tx("变基")).Tooltip(fmt.Sprintf(tx("自动储藏并变基到 %s"), name)).Label(fmt.Sprintf(tx("变基到 %s"), name)).Clicked() {
						p.request(gitops.Request{Action: gitops.Rebase, Name: name})
					}
					return
				}
				if !current && smallButton(c, btnGhost, tx("切换")).Label(fmt.Sprintf(tx("切换 %s"), name)).Clicked() {
					p.request(gitops.Request{Action: gitops.Switch, Name: name})
				}
				if p.managed[name] {
					ui.Text(c, tx("任务分支")).FontSize(12).TextColor(pal.subtle).Tooltip(tx("任务合并和清理需要保留这个分支名"))
					return
				}
				smallButton(c, btnGhost, tx("管理")).Label(fmt.Sprintf(tx("管理 %s"), name)).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(tx("重命名")).Chosen() {
						p.rename, p.branch = name, name
					}
					if !current {
						for _, a := range []gitops.Action{gitops.Delete, gitops.ForceDelete} {
							if m.Item(tx(sourceLabels[a])).Chosen() {
								p.request(gitops.Request{Action: a, Name: name})
							}
						}
					}
				})
			})
		}
	}
}

func (p *sourcePanel) stashes(c *ui.Context, pal *palette) {
	r := p.repo
	edit := !p.readOnly && r.Operation == ""
	if edit {
		textField(c, pal, &p.stashNote, btnS, true).Placeholder(tx("储藏说明（可选）")).Label(tx("储藏说明"))
		if smallUsableButton(c, btnSecondary, tx("储藏改动（含未跟踪文件）"), len(r.Changes) > 0).Clicked() {
			p.request(gitops.Request{Action: gitops.SaveStash, Message: p.stashNote})
		}
	}
	if len(r.Stashes) == 0 {
		ui.Text(c, tx("还没有储藏")).FontSize(12).TextColor(pal.subtle)
	}
	for _, entry := range r.Stashes {
		ui.Column(c).Key(entry.Ref).Gap(4).Children(func() {
			ui.Text(c, entry.Ref+" · "+entry.Subject).FontSize(12)
			ui.Row(c).Gap(4).Children(func() {
				if smallButton(c, btnGhost, tx("查看")).Label(fmt.Sprintf(tx("查看 %s"), entry.Ref)).Clicked() {
					p.preview(entry.Subject+" "+entry.Ref, func(ctx context.Context) (string, error) { return r.StashDiff(ctx, entry) })
				}
				if !edit {
					return
				}
				for _, a := range []gitops.Action{gitops.ApplyStash, gitops.PopStash, gitops.DropStash} {
					title := tx(sourceLabels[a])
					if a == gitops.DropStash {
						title = tx("删除")
					}
					if smallButton(c, btnGhost, title).Label(title + " " + entry.Ref).Clicked() {
						p.request(gitops.Request{Action: a, Name: entry.Ref})
					}
				}
			})
		})
	}
}
