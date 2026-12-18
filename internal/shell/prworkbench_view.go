package shell

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

func (s *Shell) prConfirm(c *ui.Context, pal *palette, v *wsView, tk *taskView, q *forge.Request, ready bool) {
	d := tk.pr.desk
	name := tx(prActionNames[q.Action])
	ui.Text(c, fmt.Sprintf(tx("确认%s？"), name)).FontSize(16).FontWeight(600)
	line := func(text string) { ui.Text(c, text).FontSize(13).LineHeight(1.45).Selectable() }
	if p := q.PR; p != nil {
		line(fmt.Sprintf("#%d  %s · %s → %s", p.Number, p.Title, p.Branch, p.Base))
		line(p.URL)
		if q.Action == "merge" || q.Action == "auto" {
			line(tx(prMethods[q.Method]) + " · " + p.Head)
		}
		if q.Comment.ID != "" {
			line(q.Comment.Author + " · " + q.Comment.Path + "  " + clip(q.Comment.Body, 400))
		}
		if q.Check.Name != "" {
			line(txOnly(q.Check.Name, "流水线", "构建") + " · " + q.Check.Job)
			if q.Action == "rerun" && q.Check.Workflow {
				line(tx("将重跑本次工作流中所有失败的任务。"))
			}
		}
		if tk.pr.pr == nil || p.URL != tk.pr.pr.URL || p.Head != tk.pr.pr.Head || p.Base != tk.pr.pr.Base || p.State != tk.pr.pr.State {
			line(tx("请求已更新，请返回重新核对。"))
			ready = false
		}
	}
	if q.Person.ID != "" {
		line(first(q.Person.Name, q.Person.ID) + " · " + q.Person.ID)
	}
	switch q.Action {
	case "access":
		line(fmt.Sprintf(tx("将为此仓库保存或替换 %s 访问令牌。"), forge.ProviderName(d.provider)))
	case "lookup":
		if q.Title == "" {
			line(tx("按当前分支查找并替换本会话的关联。"))
		} else {
			link, _ := prLinkOf(q.Repo, q.Title)
			line(fmt.Sprintf(tx("将此会话关联到 %s"), link))
		}
	case "edit":
		if q.Title != q.PR.Title {
			line(tx("新标题：") + q.Title)
		}
		if q.Base != q.PR.Base {
			line(tx("新目标分支：") + q.Base)
		}
		if strings.TrimSpace(q.Body) == "" && strings.TrimSpace(q.PR.Body) != "" {
			line(tx("说明会被清空。"))
		}
	case "label", "unlabel":
		line(tx("标签：") + q.Label.Name)
	case "lineComment":
		line(fmt.Sprintf(tx("%s 第 %d 行"), q.Item.Path, linediff.Line{Old: q.Spot.Old, New: q.Spot.New}.Number()))
	case "create":
		if q.Target != "" {
			line(fmt.Sprintf(tx("提交到上游仓库 %s"), q.Target))
			if q.Maintainers {
				line(tx("上游维护者可以推送到此分支。"))
			}
		}
		title := q.Title
		if q.Draft {
			title = tx("草稿") + " · " + title
		}
		line(title + " · " + q.Repo.Branch + " → " + q.Base)
		if len(d.asked) > 0 {
			var names []string
			for _, who := range d.asked {
				names = append(names, who.Name)
			}
			line(fmt.Sprintf(tx("邀请 %s"), strings.Join(names, tx("、"))))
		}
	case "fix":
		line(tx("以下内容会追加到输入框。请检查是否含有敏感信息，再发送给代理。"))
	case "auto":
		if q.PR.Forge == "bitbucket" {
			if d.noApproval {
				line(tx("检查全部通过、没有人要求修改时，由 Alcove 合并。"))
			} else {
				line(tx("检查全部通过、有人批准且没有人要求修改时，由 Alcove 合并。"))
			}
			line(tx("没有检查的请求会在 5 分钟后合并。需要 Alcove 开着，重启后继续等待。有新提交、目标分支改变或会话被删除时取消。"))
			break
		}
		line(tx("条件满足后，平台可直接合并此请求。没有需要等待的检查时，会立刻合并。"))
	case "changes":
		line(tx("此操作会更新远端仓库。"))
		if q.PR.Forge == "gitlab" {
			line(tx("你在 GitLab 上还没提交的评审草稿会一起发出。"))
		}
	case "rerun":
		line(tx("此操作会更新远端仓库。"))
		if q.PR.Forge == "bitbucket" {
			line(tx("Bitbucket 会按同一目标新开一条流水线。"))
		}
	default:
		line(tx("此操作会更新远端仓库。"))
	}
	if q.Body != "" {
		liveBox(c, pal, q.Body, false, false)
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if smallButton(c, btnSecondary, tx("取消")).Clicked() {
			d.pending = nil
		}
		level := btnPrimary
		if q.Action == "close" || q.Action == "merge" || q.Action == "auto" {
			level = btnDanger
		}
		if smallUsableButton(c, level, fmt.Sprintf(tx("确认%s"), name), ready).Clicked() {
			s.runWorkbench(v, tk, *q)
		}
	})
}

// prLinkOf reads what the user linked a request by, its number in the
// repository or its whole address: one in the repository origin was forked
// from has no number here.
func prLinkOf(repo forge.Repository, text string) (string, int) {
	text = strings.TrimSpace(text)
	if n, err := strconv.Atoi(strings.TrimPrefix(text, "#")); err == nil && n > 0 {
		return repo.Link(n), n
	}
	if n := forge.NumberOf(text); n > 0 && (strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://")) {
		return text, n
	}
	return "", 0
}

func (s *Shell) prForm(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d := tk.pr.desk
	hint := func(text string) { ui.Text(c, text).FontSize(13).TextColor(pal.subtle) }
	field := func(value *string, label string) {
		textField(c.Key(label), pal, value, btnM, true).Label(tx(label)).Placeholder(tx(label))
	}
	switch d.tab {
	case "凭据":
		hint(tx("令牌仅保存在本机凭据存储，按仓库使用。"))
		if d.repo.Provider == forge.Gitea || d.repo.Provider == "gitlab" && !strings.HasPrefix(d.repo.Web, "https://gitlab.com/") {
			ui.Row(c).Gap(8).Children(func() {
				for _, k := range []string{forge.Gitea, "gitlab"} {
					level := btnGhost
					if d.provider == k {
						level = btnSecondary
					}
					if smallButton(c, level, forge.ProviderName(k)).Clicked() {
						d.provider = k
					}
				}
			})
		}
		switch d.provider {
		case "bitbucket":
			field(&d.user, "账户邮箱（使用仓库访问令牌时留空）")
		case "github":
			hint(tx("需要安装 gh。已有 gh 登录时可直接使用。"))
		case forge.Gitea:
			hint(tx("默认使用 Git 中的凭据。"))
		case "azure":
			hint(tx("填写 Azure DevOps 个人访问令牌（PAT）。"))
		}
		textField(c.Key("pr-secret"), pal, &d.token, btnM, true).Password().Label(tx("访问令牌")).Placeholder(tx("访问令牌"))
		if smallUsableButton(c, btnPrimary, tx("保存令牌"), ready && strings.TrimSpace(d.token) != "").Clicked() {
			d.ask("access", nil, forge.Comment{}, forge.Check{})
		}
	case "关联":
		hint(tx("填写此仓库的 PR 或 MR 编号。请求在上游仓库时，粘贴它的完整链接。留空时重新查找当前分支。"))
		field(&d.number, "请求编号或链接")
		link, _ := prLinkOf(d.repo, d.number)
		if smallUsableButton(c, btnPrimary, tx("关联请求"), ready && (strings.TrimSpace(d.number) == "" || link != "")).Clicked() {
			d.ask("lookup", nil, forge.Comment{}, forge.Check{})
			d.pending.Title = strings.TrimSpace(d.number)
		}
	case "新建":
		hint(tx("源分支须已推送到 origin。工作台不会自动推送。"))
		if d.repo.Branch == "" {
			hint(tx("当前未检出分支"))
			return
		}
		s.prTargets(c, pal, v, tk, ready)
		field(&d.title, "标题")
		field(&d.base, "目标分支")
		if b := stackBase(v, tk); b != "" && strings.TrimSpace(d.base) == b {
			under, _ := stackUnder(v, tk)
			hint(fmt.Sprintf(tx("这个任务叠在「%s」上，目标分支用它的分支；那个分支也须已推送。"), clipRunes(taskTitle(under), 40)))
		}
		s.prBranches(c, pal, v, tk, nil, &d.base, ready)
		well(c, pal).Padding(8).Children(func() { bareArea(c.Key("pr-description"), &d.description, 13, 4).Placeholder(tx("说明（可选）")) })
		for i, who := range d.asked {
			ui.Row(c).Key("asked:" + who.ID).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(tx("审阅人 %s"), who.Name)).FontSize(13).Selectable()
				if smallButton(c, btnGhost, tx("移除")).Clicked() {
					d.asked = append(d.asked[:i:i], d.asked[i+1:]...)
				}
			})
		}
		s.prSeek(c, pal, v, tk, nil, ready, func(who forge.Person) {
			if !slices.ContainsFunc(d.asked, func(p forge.Person) bool { return p.ID == who.ID }) {
				d.asked = append(d.asked, who)
			}
			d.found, d.seek, d.sought = nil, "", ""
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() { toggle(c, &d.draft).Label(tx("草稿")); ui.Text(c, tx("草稿")).FontSize(13) })
		if smallUsableButton(c, btnPrimary, tx("创建请求"), ready && strings.TrimSpace(d.title) != "" && strings.TrimSpace(d.base) != "" && (d.target != "" || d.base != d.repo.Branch)).Clicked() {
			d.ask("create", nil, forge.Comment{}, forge.Check{})
		}
	default:
		if ready && tk.pr.err == "" {
			hint(tx("当前分支没有关联请求，可以新建或按编号关联。"))
		}
	}
}

func (s *Shell) prDiscussion(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	if pr.Body != "" {
		ui.Text(c, pr.Body).FontSize(13).Selectable().LineHeight(1.45)
	}
	if n := len(prOpenComments(pr)); n > 1 && s.canPRFix(tk) {
		ui.Row(c).Children(func() {
			if smallButton(c, btnSecondary, fmt.Sprintf(tx("把 %d 条未解决的评论交给代理"), n)).Clicked() {
				d.ask("fixComments", pr, forge.Comment{}, forge.Check{})
			}
		})
	}
	for i, cm := range pr.Comments {
		well(c, pal).Key(fmt.Sprintf("pr-msg-%d", i)).Gap(8).Padding(12).Children(func() {
			ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, cm.Author).FontSize(13).FontWeight(600)
				if cm.Path != "" {
					ui.Text(c, cm.Path).FontSize(12).TextColor(pal.subtle).Selectable()
				}
				if cm.Review == "approved" {
					markTag(c, pal, pal.done, tx("已批准"))
				} else if cm.Review == "changes_requested" {
					markTag(c, pal, pal.waiting, tx("要求修改"))
				}
				if cm.Resolved {
					markTag(c, pal, pal.done, tx("已解决"))
				}
				if !cm.At.IsZero() {
					ui.Text(c, when(cm.At)).FontSize(12).TextColor(pal.subtle)
				}
			})
			if cm.Body != "" {
				ui.Text(c, cm.Body).FontSize(13).LineHeight(1.45).Selectable()
			}
			ui.Row(c).Wrap().Gap(8).Children(func() {
				if cm.Thread != "" {
					if smallButton(c, btnSecondary, tx("回复")).Clicked() {
						d.reply = cm
					}
				} else if cm.Body != "" && smallButton(c, btnSecondary, tx("引用回复")).Clicked() {
					d.reply = cm
				}
				if cm.Resolvable {
					op := "resolve"
					if cm.Resolved {
						op = "unresolve"
					}
					if smallUsableButton(c, btnGhost, tx(prActionNames[op]), ready).Clicked() {
						d.ask(op, pr, cm, forge.Check{})
					}
				}
				if cm.Body != "" && s.canPRFix(tk) && smallButton(c, btnGhost, tx("交给代理修复")).Clicked() {
					d.ask("fix", pr, cm, forge.Check{})
				}
			})
		})
	}
	if d.reply.ID != "" {
		ui.Row(c).Gap(8).Children(func() {
			overviewLine(c, fmt.Sprintf(tx("回复 %s"), d.reply.Author)+" · "+d.reply.Body)
			if smallButton(c, btnGhost, tx("取消回复")).Clicked() {
				d.reply = forge.Comment{}
			}
		})
	}
	well(c, pal).Padding(8).Children(func() { bareArea(c.Key("pr-reply"), &d.body, 13, 3).Placeholder(tx("输入评论或评审意见")) })
	ui.Row(c).Gap(8).Wrap().Children(func() {
		action := "comment"
		if d.reply.Thread != "" {
			action = "reply"
		}
		if smallUsableButton(c, btnPrimary, tx(prActionNames[action]), ready && strings.TrimSpace(d.body) != "").Clicked() {
			d.ask(action, pr, d.reply, forge.Check{})
		}
		if d.reply.ID != "" || pr.State != "open" {
			return
		}
		// GitHub and Gitea take no request for changes without its reason.
		reason := strings.TrimSpace(d.body) != "" || pr.Forge != "github" && pr.Forge != forge.Gitea
		if smallUsableButton(c, btnSecondary, tx("请求修改"), ready && reason).Clicked() {
			d.ask("changes", pr, forge.Comment{}, forge.Check{})
		}
		if smallUsableButton(c, btnSecondary, tx("批准"), ready).Clicked() {
			d.ask("approve", pr, forge.Comment{}, forge.Check{})
		}
	})
}

func (s *Shell) canPRFix(tk *taskView) bool {
	return !s.readOnly(tk) && tk.meta.HeldBy == "" && tk.meta.HandedTo == "" && (!tk.isTerminal() || tk.term != nil && tk.term.sessionStarted && !tk.term.needsTerminal)
}

func (s *Shell) prChecks(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	ui.Text(c, fmt.Sprintf(tx("检查通过 %d / %d"), pr.Passed(), len(pr.Checks))).FontSize(13)
	failed := 0
	for _, ck := range pr.Checks {
		if ck.State == "failure" {
			failed++
		}
	}
	if failed > 1 && s.canPRFix(tk) {
		ui.Row(c).Children(func() {
			if smallButton(c, btnSecondary, fmt.Sprintf(tx("把 %d 项失败的检查交给代理"), failed)).Clicked() {
				d.ask("fixChecks", pr, forge.Comment{}, forge.Check{})
			}
		})
	}
	for i, ck := range pr.Checks {
		ui.Column(c).Key(fmt.Sprintf("pr-check-%d", i)).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				stateMark(c, pal, checkMark(ck.State))
				ui.Text(c, txOnly(ck.Name, "流水线", "构建")).FontSize(13).Selectable()
				if ck.URL != "" && smallButton(c, btnGhost, tx("详情")).Clicked() {
					s.followLink(nil, ck.URL)
				}
				if ck.State != "failure" {
					return
				}
				if ck.Job != "" {
					if smallUsableButton(c, btnSecondary, tx("失败日志"), ready).Clicked() {
						s.runWorkbench(v, tk, forge.Request{Repo: d.repo, PR: pr, Action: "log", Check: ck})
					}
					if smallUsableButton(c, btnSecondary, tx("重跑检查"), ready).Clicked() {
						d.ask("rerun", pr, forge.Comment{}, ck)
					}
				}
				if s.canPRFix(tk) && smallButton(c, btnGhost, tx("交给代理修复")).Clicked() {
					d.ask("fix", pr, forge.Comment{}, ck)
				}
			})
			if d.loaded == prListKey("log", pr) && ck.Job != "" && ck.Job == d.logJob {
				liveBox(c, pal, d.result.Log, true, true)
			}
		})
	}
}

func (d *prWorkbench) prMerge(c *ui.Context, pal *palette, pr *forge.PR, ready bool) {
	action := func(op string, on bool) {
		if smallUsableButton(c, btnSecondary, tx(prActionNames[op]), ready && on).Clicked() {
			d.ask(op, pr, forge.Comment{}, forge.Check{})
		}
	}
	if pr.State == "merged" {
		ui.Text(c, tx("此请求已合并")).FontSize(13)
		return
	}
	if pr.State == "closed" {
		if pr.Forge != "bitbucket" {
			action("reopen", true)
		} else {
			ui.Text(c, tx("已拒绝的请求需要重新创建")).FontSize(13)
		}
		return
	}
	if !pr.Draft {
		ui.Row(c).Wrap().Gap(8).Children(func() {
			for _, method := range d.repo.Methods() {
				level := btnGhost
				if d.method == method {
					level = btnSecondary
				}
				if smallButton(c, level, tx(prMethods[method])).Clicked() {
					d.method = method
				}
			}
		})
		ui.Row(c).Wrap().Gap(8).Children(func() {
			action("merge", pr.Head != "" && pr.Mergeable != "conflicting")
			switch {
			case pr.Forge == "bitbucket":
			case pr.Forge == forge.Gitea: // does not say whether it is on
				action("auto", pr.Head != "")
				action("cancelAuto", true)
			case pr.Auto:
				action("cancelAuto", true)
			default:
				action("auto", pr.Head != "")
			}
		})
		if pr.Forge == "bitbucket" {
			d.prAutoBitbucket(c, pal, pr, ready)
		}
	}
	ui.Row(c).Wrap().Gap(8).Children(func() {
		if pr.Draft {
			action("ready", true)
		} else {
			action("draft", true)
		}
		action("close", true)
	})
}

// prReviewers is who is asked to review, with the way to take one off and to
// ask another while the request is open.
func (s *Shell) prReviewers(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	ask := func(action string, who forge.Person) {
		d.ask(action, pr, forge.Comment{}, forge.Check{})
		d.pending.Person = who
	}
	if len(pr.Reviewers) == 0 {
		ui.Text(c, tx("暂无指派的审阅人")).FontSize(13).TextColor(pal.subtle)
	}
	for i, name := range pr.Reviewers {
		ui.Row(c).Key(fmt.Sprintf("reviewer:%d", i)).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(13).Selectable()
			if pr.State == "open" && i < len(pr.People) && pr.People[i].ID != "" && smallUsableButton(c, btnGhost, tx("移除"), ready).Label(fmt.Sprintf(tx("移除 %s"), name)).Clicked() {
				ask("uninvite", pr.People[i])
			}
		})
	}
	if pr.State == "open" {
		s.prSeek(c, pal, v, tk, pr, ready, func(who forge.Person) { ask("invite", who) })
	}
}

// prSeek finds a reviewer by name: pick takes the one chosen, or what was
// typed when the forge can be asked for it as it is.
func (s *Shell) prSeek(c *ui.Context, pal *palette, v *wsView, tk *taskView, pr *forge.PR, ready bool, pick func(forge.Person)) {
	d := tk.pr.desk
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		textField(c.Key("pr-seek"), pal, &d.seek, btnM, true).Label(tx("查找审阅人")).Placeholder(tx("审阅人的姓名或账号")).Grow(1).MinWidth(0)
		text := strings.TrimSpace(d.seek)
		if smallUsableButton(c, btnSecondary, tx("查找"), ready && text != "").Clicked() {
			s.runWorkbench(v, tk, forge.Request{Repo: d.repo, PR: pr, Action: "people", Title: text, Target: d.target})
		}
	})
	row := func(who forge.Person, label string) {
		ui.Row(c).Key("found:" + who.ID).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(13).Selectable()
			if smallUsableButton(c, btnGhost, tx("选择"), ready).Label(fmt.Sprintf(tx("选择 %s"), who.Name)).Clicked() {
				pick(who)
			}
		})
	}
	listed := false
	typed := forge.PersonID(d.repo.Provider, d.seek)
	for _, who := range d.found {
		listed = listed || who.ID == typed
		row(who, who.Name)
	}
	if d.sought != "" && len(d.found) == 0 {
		ui.Text(c, fmt.Sprintf(tx("没有找到「%s」"), d.sought)).FontSize(13).TextColor(pal.subtle)
	}
	// A team, or someone the search does not list: by id.
	if typed != "" && !listed {
		row(forge.Person{ID: typed, Name: typed}, fmt.Sprintf(tx("直接使用 %s"), typed))
	}
}

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
