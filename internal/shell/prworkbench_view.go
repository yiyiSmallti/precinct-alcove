package shell

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
)

func (s *Shell) prConfirm(c *ui.Context, pal *palette, v *wsView, tk *taskView, q *forge.Request, ready bool) {
	d := tk.pr.desk
	name := prActionNames[q.Action]
	ui.Text(c, "确认"+name+"？").FontSize(16).FontWeight(600)
	line := func(text string) { ui.Text(c, text).FontSize(13).LineHeight(1.45).Selectable() }
	if p := q.PR; p != nil {
		line(fmt.Sprintf("#%d  %s · %s → %s", p.Number, p.Title, p.Branch, p.Base))
		line(p.URL)
		if q.Action == "merge" || q.Action == "auto" {
			line(prMethods[q.Method] + " · " + p.Head)
		}
		if q.Comment.ID != "" {
			line(q.Comment.Author + " · " + q.Comment.Path + "  " + clip(q.Comment.Body, 400))
		}
		if q.Check.Name != "" {
			line(q.Check.Name + " · " + q.Check.Job)
			if q.Action == "rerun" && q.Check.Workflow {
				line("将重跑本次工作流中所有失败的任务。")
			}
		}
		if tk.pr.pr == nil || p.URL != tk.pr.pr.URL || p.Head != tk.pr.pr.Head || p.Base != tk.pr.pr.Base || p.State != tk.pr.pr.State {
			line("请求已更新，请返回重新核对。")
			ready = false
		}
	}
	switch q.Action {
	case "access":
		line("将为此仓库保存或替换 " + forge.ProviderName(d.provider) + " 访问令牌。")
	case "lookup":
		if q.Title == "" {
			line("按当前分支查找并替换本会话的关联。")
		} else {
			line("将此会话关联到 " + q.Repo.Link(mustPRNumber(q.Title)))
		}
	case "create":
		title := q.Title
		if q.Draft {
			title = "草稿 · " + title
		}
		line(title + " · " + q.Repo.Branch + " → " + q.Base)
		if len(q.Reviewers) > 0 {
			line("邀请 " + strings.Join(q.Reviewers, "、"))
		}
	case "fix":
		line("以下内容会追加到输入框。请检查是否含有敏感信息，再发送给代理。")
	case "auto":
		line("条件满足后，平台可直接合并此请求。")
	default:
		line("此操作会更新远端仓库。")
	}
	if q.Body != "" {
		liveBox(c, pal, q.Body, false, false)
	}
	ui.Row(c).Gap(8).Children(func() {
		if smallButton(c, btnSecondary, "取消").Clicked() {
			d.pending = nil
		}
		level := btnPrimary
		if q.Action == "close" || q.Action == "merge" || q.Action == "auto" {
			level = btnDanger
		}
		if smallUsableButton(c, level, "确认"+name, ready).Clicked() {
			s.runWorkbench(v, tk, *q)
		}
	})
}

func mustPRNumber(v string) int { n, _ := strconv.Atoi(strings.TrimSpace(v)); return n }

func (s *Shell) prForm(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d := tk.pr.desk
	hint := func(text string) { ui.Text(c, text).FontSize(13).TextColor(pal.subtle) }
	field := func(value *string, label string) {
		textField(c.Key(label), pal, value, btnM, true).Label(label).Placeholder(label)
	}
	switch d.tab {
	case "凭据":
		hint("令牌仅保存在本机凭据存储，按仓库使用。")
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
			hint("需要安装 gh。已有 gh 登录时可直接使用。")
		case forge.Gitea:
			hint("默认使用 Git 中的凭据。")
		case "azure":
			hint("填写 Azure DevOps 个人访问令牌（PAT）。")
		}
		textField(c.Key("pr-secret"), pal, &d.token, btnM, true).Password().Label("访问令牌").Placeholder("访问令牌")
		if smallUsableButton(c, btnPrimary, "保存令牌", ready && strings.TrimSpace(d.token) != "").Clicked() {
			d.ask("access", nil, forge.Comment{}, forge.Check{})
		}
	case "关联":
		hint("填写此仓库的 PR 或 MR 编号。留空时重新查找当前分支。")
		field(&d.number, "请求编号")
		if smallUsableButton(c, btnPrimary, "关联请求", ready && (d.number == "" || mustPRNumber(d.number) > 0)).Clicked() {
			d.ask("lookup", nil, forge.Comment{}, forge.Check{})
			d.pending.Title = strings.TrimSpace(d.number)
		}
	case "新建":
		hint("源分支须已推送到 origin。工作台不会自动推送。")
		if d.repo.Branch == "" {
			hint("当前未检出分支")
			return
		}
		field(&d.title, "标题")
		field(&d.base, "目标分支")
		well(c, pal).Padding(8).Children(func() { bareArea(c.Key("pr-description"), &d.description, 13, 4).Placeholder("说明（可选）") })
		how := map[string]string{"gitlab": "数字用户 ID", "azure": "身份 GUID", "bitbucket": "用户 UUID", "github": "登录名", forge.Gitea: "登录名"}
		field(&d.reviewers, "审阅人"+how[d.repo.Provider]+"（可选，逗号分隔）")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() { toggle(c, &d.draft).Label("草稿"); ui.Text(c, "草稿").FontSize(13) })
		if smallUsableButton(c, btnPrimary, "创建请求", ready && strings.TrimSpace(d.title) != "" && strings.TrimSpace(d.base) != "" && d.base != d.repo.Branch).Clicked() {
			d.ask("create", nil, forge.Comment{}, forge.Check{})
		}
	default:
		if ready && tk.pr.err == "" {
			hint("当前分支没有关联请求，可以新建或按编号关联。")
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
			if smallButton(c, btnSecondary, fmt.Sprintf("把 %d 条未解决的评论交给代理", n)).Clicked() {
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
					markTag(c, pal, pal.done, "已批准")
				} else if cm.Review == "changes_requested" {
					markTag(c, pal, pal.waiting, "要求修改")
				}
				if cm.Resolved {
					markTag(c, pal, pal.done, "已解决")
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
					if smallButton(c, btnSecondary, "回复").Clicked() {
						d.reply = cm
					}
				} else if cm.Body != "" && smallButton(c, btnSecondary, "引用回复").Clicked() {
					d.reply = cm
				}
				if cm.Resolvable {
					op := "resolve"
					if cm.Resolved {
						op = "unresolve"
					}
					if smallUsableButton(c, btnGhost, prActionNames[op], ready).Clicked() {
						d.ask(op, pr, cm, forge.Check{})
					}
				}
				if cm.Body != "" && s.canPRFix(tk) && smallButton(c, btnGhost, "交给代理修复").Clicked() {
					d.ask("fix", pr, cm, forge.Check{})
				}
			})
		})
	}
	if d.reply.ID != "" {
		ui.Row(c).Gap(8).Children(func() {
			overviewLine(c, "回复 "+d.reply.Author+" · "+d.reply.Body)
			if smallButton(c, btnGhost, "取消回复").Clicked() {
				d.reply = forge.Comment{}
			}
		})
	}
	well(c, pal).Padding(8).Children(func() { bareArea(c.Key("pr-reply"), &d.body, 13, 3).Placeholder("输入评论或评审意见") })
	ui.Row(c).Gap(8).Wrap().Children(func() {
		action := "comment"
		if d.reply.Thread != "" {
			action = "reply"
		}
		if smallUsableButton(c, btnPrimary, prActionNames[action], ready && strings.TrimSpace(d.body) != "").Clicked() {
			d.ask(action, pr, d.reply, forge.Check{})
		}
		if d.reply.ID != "" || pr.State != "open" {
			return
		}
		if pr.Forge == "github" || pr.Forge == forge.Gitea {
			if smallUsableButton(c, btnSecondary, "请求修改", ready && strings.TrimSpace(d.body) != "").Clicked() {
				d.ask("changes", pr, forge.Comment{}, forge.Check{})
			}
		} else if d.body != "" {
			return
		}
		if pr.Forge == "azure" && smallUsableButton(c, btnSecondary, "请求修改", ready).Clicked() {
			d.ask("changes", pr, forge.Comment{}, forge.Check{})
		}
		if smallUsableButton(c, btnSecondary, "批准", ready).Clicked() {
			d.ask("approve", pr, forge.Comment{}, forge.Check{})
		}
	})
}

func (s *Shell) canPRFix(tk *taskView) bool {
	return !s.readOnly(tk) && tk.meta.HeldBy == "" && tk.meta.HandedTo == "" && (!tk.isTerminal() || tk.term != nil && tk.term.sessionStarted && !tk.term.needsTerminal)
}

func (s *Shell) prChecks(c *ui.Context, pal *palette, v *wsView, tk *taskView, ready bool) {
	d, pr := tk.pr.desk, tk.pr.pr
	ui.Text(c, fmt.Sprintf("检查通过 %d / %d", pr.Passed(), len(pr.Checks))).FontSize(13)
	failed := 0
	for _, ck := range pr.Checks {
		if ck.State == "failure" {
			failed++
		}
	}
	if failed > 1 && s.canPRFix(tk) {
		ui.Row(c).Children(func() {
			if smallButton(c, btnSecondary, fmt.Sprintf("把 %d 项失败的检查交给代理", failed)).Clicked() {
				d.ask("fixChecks", pr, forge.Comment{}, forge.Check{})
			}
		})
	}
	for i, ck := range pr.Checks {
		ui.Column(c).Key(fmt.Sprintf("pr-check-%d", i)).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				stateMark(c, pal, checkMark(ck.State))
				ui.Text(c, ck.Name).FontSize(13).Selectable()
				if ck.URL != "" && smallButton(c, btnGhost, "详情").Clicked() {
					go openURL(ck.URL)
				}
				if ck.State != "failure" {
					return
				}
				if ck.Job != "" {
					if smallUsableButton(c, btnSecondary, "失败日志", ready).Clicked() {
						s.runWorkbench(v, tk, forge.Request{Repo: d.repo, PR: pr, Action: "log", Check: ck})
					}
					if smallUsableButton(c, btnSecondary, "重跑检查", ready).Clicked() {
						d.ask("rerun", pr, forge.Comment{}, ck)
					}
				}
				if s.canPRFix(tk) && smallButton(c, btnGhost, "交给代理修复").Clicked() {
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
		if smallUsableButton(c, btnSecondary, prActionNames[op], ready && on).Clicked() {
			d.ask(op, pr, forge.Comment{}, forge.Check{})
		}
	}
	if pr.State == "merged" {
		ui.Text(c, "此请求已合并").FontSize(13)
		return
	}
	if pr.State == "closed" {
		if pr.Forge != "bitbucket" {
			action("reopen", true)
		} else {
			ui.Text(c, "已拒绝的请求需要重新创建").FontSize(13)
		}
		return
	}
	if pr.Draft {
		if pr.Forge == "github" || pr.Forge == "azure" {
			action("ready", true)
		} else {
			ui.Text(c, "请在平台上将草稿标记为可评审").FontSize(13)
		}
	} else {
		ui.Row(c).Wrap().Gap(8).Children(func() {
			for _, method := range d.repo.Methods() {
				level := btnGhost
				if d.method == method {
					level = btnSecondary
				}
				if smallButton(c, level, prMethods[method]).Clicked() {
					d.method = method
				}
			}
		})
		ui.Row(c).Wrap().Gap(8).Children(func() {
			action("merge", pr.Head != "" && pr.Mergeable != "conflicting")
			if pr.Forge == "github" || pr.Forge == "gitlab" || pr.Forge == "azure" {
				if pr.Auto {
					action("cancelAuto", true)
				} else {
					action("auto", pr.Head != "")
				}
			}
		})
	}
	action("close", true)
}
