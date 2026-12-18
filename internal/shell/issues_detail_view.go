package shell

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// issueStates are the states d can be put in. GitHub, GitLab and the like have
// two; Jira's and Linear's are the ones the service names for this issue.
func (s *Shell) issueStates(d *issues.Issue) []issues.StateOption {
	if len(d.Transitions) > 0 {
		return d.Transitions
	}
	if d.Provider == issues.ProviderJira {
		return nil // which ones lead on from here comes with the issue itself
	}
	return s.issues.detailMeta.States
}

// inIssueState reports whether d is in st already.
func inIssueState(d *issues.Issue, st issues.StateOption) bool {
	switch d.Provider {
	case issues.ProviderLinear:
		return st.ID == d.StateID
	case issues.ProviderJira: // st.ID is a transition's, not a state's
		return strings.EqualFold(st.Name, d.State)
	}
	return (st.ID == "closed") == d.IsClosed()
}

func issueStateChange(p issues.Provider, id string) issues.UpdateInput {
	switch p {
	case issues.ProviderLinear:
		return issues.UpdateInput{StateID: &id}
	case issues.ProviderJira:
		return issues.UpdateInput{TransitionID: &id}
	}
	return issues.UpdateInput{State: &id}
}

func hasIssueUser(list []issues.User, who issues.User) bool {
	return slices.ContainsFunc(list, func(u issues.User) bool {
		return u.ID != "" && u.ID == who.ID || u.Login != "" && strings.EqualFold(u.Login, who.Login)
	})
}

func hasIssueLabel(list []issues.Label, name string) bool {
	return slices.ContainsFunc(list, func(l issues.Label) bool { return strings.EqualFold(l.Name, name) })
}

// removableChip is something set on an issue, with a cross that takes it off.
func removableChip(c *ui.Context, pal *palette, key, text, remove string, usable bool) bool {
	chip := chipButton(c, pal, key, remove, false)
	chip.Children(func() {
		ui.Text(c, text).FontSize(12).SingleLine().Ellipsis("…").MaxWidth(220)
		ui.Icon(c, icClose).Size(10, 10).TextColor(pal.subtle).Shrink(0)
	})
	return chip.Clicked() && usable
}

func (s *Shell) issueDetailPane(c *ui.Context, pal *palette, d *issues.Issue) {
	u := &s.issues
	t := c.Theme()
	ref := u.sel
	busy := u.busy[ref]
	usable := !busy && !u.detailLoading

	ui.Row(c).Padding(8, 12, 8, 24).Gap(8).AlignItems(ui.Center).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, ref.key).FontSize(12.5).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
		if st := d.StateLabel(); st != "" {
			tone := "accent"
			if d.IsClosed() {
				tone = "done"
			}
			toneTag(c, pal, tone, st)
		}
		if busy || u.detailLoading {
			ui.Spinner(c)
		}
		ui.Spacer(c)
		if isWebPage(d.URL) && iconButton(c, pal, icExtLink, tx("在浏览器打开"), false).Clicked() {
			openWebPage(c, d.URL)
		}
		if iconButton(c, pal, icClose, tx("关闭详情"), false).Clicked() {
			s.closeIssueDetail()
		}
	})
	if u.detail == nil {
		return
	}

	ui.Scroll(c).Key("issue:" + ref.source + ref.target + ref.key).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(20, 24, 32).Gap(16).Children(func() {
			heading(c, d.Title, headingDetail).LineHeight(1.4).Selectable()
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if button(c, btnPrimary, tx("从 Issue 开任务")).Clicked() {
					s.startIssueTask(*d, nil, "", "")
				}
				if len(s.workspaces) > 1 {
					s.issueWorkspacePicker(c, pal, "detail-ws", tx("在指定的工作区开任务"), "", func(id string) { s.startIssueTask(*d, nil, "", id) })
				}
			})

			if u.detailErr != "" {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx("详情没有读出来：")+u.detailErr).FontSize(12.5).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
					if smallButton(c, btnSecondary, tx("重试")).Clicked() {
						s.reloadIssueDetail()
					}
				})
			}
			if u.changeErr != "" {
				ui.Text(c, u.changeErr).FontSize(12.5).TextColor(t.Danger).Selectable()
			}

			ui.Column(c).Children(func() { s.issueFacts(c, pal, d, usable) })
			if u.detailMetaErr != "" {
				ui.Text(c, u.detailMetaErr).FontSize(12).TextColor(t.TextMuted).Selectable()
			}

			ui.Column(c).Gap(8).Children(func() {
				heading(c, tx("描述"), headingCard)
				switch {
				case strings.TrimSpace(d.Body) != "":
					markdown.View(c, d.Body, pal.md)
				case u.detailLoading:
					ui.Text(c, tx("正在读取描述…")).FontSize(13).TextColor(pal.subtle)
				default:
					ui.Text(c, tx("没有描述")).FontSize(13).TextColor(pal.subtle)
				}
			})

			ui.Column(c).Gap(8).Children(func() {
				heading(c, txn("评论（%d）", max(len(d.Comments), d.CommentsCount)), headingCard)
				if d.CommentsNote != "" {
					ui.Text(c, d.CommentsNote).FontSize(11.5).TextColor(t.TextMuted)
				}
				for _, cm := range d.Comments {
					ui.Column(c).Key("comment:"+cm.ID).Padding(12, 0).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							who := cm.Author.Display()
							if who == "" {
								who = tx("未知用户")
							}
							ui.Text(c, who).FontSize(12.5).FontWeight(600).SingleLine()
							ui.Spacer(c)
							if !cm.CreatedAt.IsZero() {
								ui.Text(c, issueAge(cm.CreatedAt)).FontSize(11.5).TextColor(pal.subtle).SingleLine()
							}
						})
						markdown.View(c, cm.Body, pal.md)
					})
				}
				box := s.issueComment(ref)
				areaField(c.Key("comment-box"), pal, box, btnM, !busy).Placeholder(tx("写下评论…")).MinHeight(72)
				ui.Row(c).Children(func() {
					can := usable && strings.TrimSpace(*box) != ""
					if usableButton(c, btnSecondary, tx("发表评论"), can).Clicked() && can {
						s.postIssueComment()
					}
				})
			})
		})
	})
}

// issueFacts are what is set on d, each changed where it stands, and where it
// comes from.
func (s *Shell) issueFacts(c *ui.Context, pal *palette, d *issues.Issue, usable bool) {
	u := &s.issues
	detailRow(c, pal, tx("状态"), true, func() {
		opts := make([]pickOption, 0, 4)
		for _, st := range s.issueStates(d) {
			opts = append(opts, pickOption{id: st.ID, text: st.Name, on: inIssueState(d, st)})
		}
		now := d.StateLabel()
		if now == "" {
			now = tx("未知")
		}
		s.issuePicker(c, pal, "set-state", tx("改状态"), now, false, usable, opts, "", func(id string) {
			for _, o := range opts {
				if o.id == id && !o.on {
					s.changeIssue(issueStateChange(d.Provider, id))
				}
			}
		})
	})
	detailRow(c, pal, tx("负责人"), false, func() {
		for _, a := range d.Assignees {
			if removableChip(c, pal, "who:"+a.Handle(), a.Display(), tx("移除负责人 ")+a.Display(), usable) {
				s.changeIssue(issues.UpdateInput{RemoveAssignees: []string{a.Handle()}})
			}
		}
		people := slices.DeleteFunc(slices.Clone(u.detailMeta.Assignees), func(p issues.User) bool { return hasIssueUser(d.Assignees, p) })
		s.issuePicker(c, pal, "add-who", tx("添加负责人"), tx("添加"), false, usable, userOptions(people, func(issues.User) bool { return false }), tx("使用"), func(id string) {
			s.changeIssue(issues.UpdateInput{AddAssignees: []string{id}})
		})
	})
	detailRow(c, pal, tx("标签"), false, func() {
		for _, lb := range d.Labels {
			if removableChip(c, pal, "label:"+lb.Name, lb.Name, tx("移除标签 ")+lb.Name, usable) {
				s.changeIssue(issues.UpdateInput{RemoveLabels: []string{lb.Name}})
			}
		}
		rest := slices.DeleteFunc(slices.Clone(u.detailMeta.Labels), func(l issues.Label) bool { return hasIssueLabel(d.Labels, l.Name) })
		s.issuePicker(c, pal, "add-label", tx("添加标签"), tx("添加"), false, usable, labelOptions(rest, func(string) bool { return false }), tx("使用"), func(id string) {
			s.changeIssue(issues.UpdateInput{AddLabels: []string{id}})
		})
	})
	if d.Repo != "" {
		detailRow(c, pal, tx("仓库"), false, func() { detailText(c, d.Repo).Tooltip(d.Repo) })
	}
	if who := d.Author.Display(); who != "" {
		detailRow(c, pal, tx("作者"), false, func() { detailText(c, who) })
	}
	if !d.UpdatedAt.IsZero() {
		detailRow(c, pal, tx("更新时间"), false, func() { detailText(c, issueAge(d.UpdatedAt)) })
	}
}
