package shell

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

var gitCommitCommand = regexp.MustCompile(`\bgit(?:\s+-C\s+(?:"[^"]*"|'[^']*'|\S+))?\s+commit\b`)

func (s *Shell) gitPRButtons(c *ui.Context, v *wsView, t *taskView) {
	pr := t.pr.pr
	if pr == nil || s.isRemote() || v.ws.OwnerName() != workspace.Personal || !s.gitPRMatches(v, t) {
		return
	}
	failed := pr.ChecksState() == "failure"
	if !failed && len(pr.Comments) == 0 {
		return
	}
	ui.Row(c).Wrap().Gap(8).Children(func() {
		if failed && smallButton(c, btnSecondary, tx("修复 CI 检查")).Clicked() {
			s.openGitReview(v, t, "fixChecks")
		}
		if len(pr.Comments) > 0 && smallButton(c, btnSecondary, tx("处理 PR 评论")).Clicked() {
			s.openGitReview(v, t, "resolveComments")
		}
	})
}

func (s *Shell) gitPRMatches(v *wsView, t *taskView) bool {
	dir := s.prDir(v, t)
	return dir != "" && workspace.SamePath(dir, taskDir(v, t))
}

func (s *Shell) gitReviewInput(g *gitReview, id string) *app.GitInput {
	v := s.view(g.ws)
	if v == nil {
		return &app.GitInput{}
	}
	t := v.tasks[g.task]
	if t == nil || t.meta.Worktree != g.wt {
		return &app.GitInput{}
	}
	if t.pr.pr != nil && !s.gitPRMatches(v, t) {
		switch id {
		case "pullRequest", "fixChecks", "resolveComments":
			return &app.GitInput{}
		}
	}
	return gitInput(t, id)
}

// Bind task evidence once, so changing actions does not replace an edited
// error log, or attach a PR from the other checkout.
func gitInput(t *taskView, id string) *app.GitInput {
	in := &app.GitInput{}
	if t == nil {
		return in
	}
	if t.meta.Worktree != nil {
		in.Base = t.meta.Worktree.Base
	}
	if pr := t.pr.pr; pr != nil && id == "pullRequest" {
		in.CurrentTitle = pr.Title
		if pr.Base != "" {
			in.Base = pr.Base
		}
	}
	for _, e := range t.session.Entries {
		switch e.Kind {
		case events.User:
			if in.FirstPrompt == "" {
				in.FirstPrompt = promptText(e.Text)
			}
		case events.Assistant:
			if in.AssistantMessage == "" && !e.Streaming {
				in.AssistantMessage = e.Text
			}
		case events.Tool:
			cmd := firstString(e.Args, "command", "cmd")
			if e.Done && (id == "fixCommitFailure" && gitCommitCommand.MatchString(cmd) || id == "fixPushFailure" && prPush.MatchString(cmd)) {
				in.Details = ""
				if e.IsError || e.ExitCode != nil && *e.ExitCode != 0 {
					in.Details = netproxy.Redact(e.Result)
				}
			}
		}
	}
	if pr := t.pr.pr; pr != nil && (id == "fixChecks" || id == "resolveComments") {
		var b strings.Builder
		fmt.Fprintf(&b, "PR #%d · %s · %s\n%s\n", pr.Number, pr.Title, pr.Head, pr.URL)
		if id == "fixChecks" {
			for _, ck := range pr.Checks {
				if ck.State == "failure" {
					fmt.Fprintf(&b, "%s · %s\n", ck.Name, ck.URL)
				}
			}
		} else {
			for _, cm := range pr.Comments {
				fmt.Fprintf(&b, "%s %s %s\n%s\n", cm.Author, cm.Path, cm.Review, cm.Body)
			}
		}
		in.Details = netproxy.Redact(b.String())
	}
	return in
}

func gitActionTitle(a app.GitAction) string {
	switch a.ID {
	case "commitMessage":
		return tx("生成提交信息")
	case "pullRequest":
		return tx("生成 PR 标题和正文")
	case "branchName":
		return tx("生成分支名")
	case "fixCommitFailure":
		return tx("修复提交失败")
	case "fixPushFailure":
		return tx("修复推送失败")
	case "fixChecks":
		return tx("修复 CI 检查")
	case "resolveConflicts":
		return tx("解决冲突")
	case "resolveComments":
		return tx("处理 PR 评论")
	}
	return a.Label
}

func gitActionPicker(c *ui.Context, id string, enabled bool) app.GitAction {
	a := app.GitActions[0]
	var labels []string
	for _, candidate := range app.GitActions {
		labels = append(labels, gitActionTitle(candidate))
		if candidate.ID == id {
			a = candidate
		}
	}
	value := gitActionTitle(a)
	if ui.Select(c, &value, labels).Width(240).Label(tx("Git 动作")).Disabled(!enabled).Changed() {
		for _, candidate := range app.GitActions {
			if value == gitActionTitle(candidate) {
				return candidate
			}
		}
	}
	return a
}

func (s *Shell) gitActionForm(c *ui.Context, pal *palette, g *gitReview) {
	cardBox(c, pal, cardPlain).Gap(8).Padding(12).Children(func() {
		ui.Text(c, tx("AI 动作")).FontSize(13).FontWeight(600)
		a := gitActionPicker(c, g.action, !g.dirty())
		g.action = a.ID
		in := g.inputs[a.ID]
		if in == nil {
			in = s.gitReviewInput(g, a.ID)
			g.inputs[a.ID] = in
		}
		ui.Column(c).Key(a.ID).Gap(8).Children(func() {
			hint := tx("补充要求（可选）")
			if a.ID == "commitMessage" || a.ID == "pullRequest" {
				textField(c, pal, &in.LinkedIssue, btnM, true).Label(tx("关联 Issue")).Placeholder(tx("关联 Issue 编号（可选）"))
			}
			switch a.ID {
			case "pullRequest":
				textField(c, pal, &in.Base, btnM, true).Label(tx("目标分支")).Placeholder(tx("目标分支，留空使用远端默认分支或 main"))
				textField(c, pal, &in.CurrentTitle, btnM, true).Label(tx("PR 标题草稿")).Placeholder(tx("已有 PR 标题（可选）"))
				areaField(c, pal, &in.CurrentBody, btnM, true).Label(tx("PR 正文草稿")).Lines(2, 6).Placeholder(tx("已有 PR 正文（可选）"))
			case "fixCommitFailure", "fixPushFailure":
				hint = tx("粘贴失败输出，先移除令牌和密码")
			case "fixChecks":
				hint = tx("失败检查和日志，留空由 Agent 查询当前 PR")
			case "resolveComments":
				hint = tx("待处理的评论，留空由 Agent 查询当前 PR")
			}
			areaField(c, pal, &in.Details, btnM, true).Lines(2, 6).Label(tx("补充材料")).Placeholder(hint)
			message := tx("在当前目录新开任务，写入和命令需审批")
			if a.Text {
				message = tx("在只读任务中生成，可从对话复制结果")
			}
			ui.Text(c, fmt.Sprintf(tx("%s。执行者和提示词可在设置 › Agent 中调整。"), message)).FontSize(12).TextColor(pal.subtle)
			ready := !g.dirty()
			if a.ID == "fixCommitFailure" || a.ID == "fixPushFailure" {
				ready = ready && strings.TrimSpace(in.Details) != ""
			}
			if a.ID == "resolveConflicts" {
				ready = ready && (len(g.state.Files) > 0 || g.state.Operation != "")
			}
			if usableButton(c, btnPrimary, tx("启动 AI 动作"), ready).Clicked() {
				s.runGitAction(g, a.ID, *in)
			}
		})
	})
}

func (s *Shell) runGitAction(g *gitReview, id string, in app.GitInput) {
	if g.busy || g.dirty() || s.isRemote() {
		return
	}
	g.busy, g.err = true, ""
	ws, wt, st := g.ws, g.wt, g.state
	go func() {
		task, prompt, err := s.App.PrepareGitAction(ws, id, wt, st, in)
		s.post(func() {
			g.busy = false
			if s.gitReview != g || s.isRemote() {
				return
			}
			if err != nil {
				g.err = tx(err.Error())
				return
			}
			g.preview = &gitActionPreview{task: task, prompt: prompt}
		})
	}()
}

type gitActionPreview struct {
	task   tasks.Task
	prompt string
}

// Send only this reviewed buffer. Never re-read a changed patch or template
// between the confirmation and creating the conversation.
func (s *Shell) gitPromptPreview(c *ui.Context, pal *palette, g *gitReview) {
	p := g.preview
	ui.Text(c, fmt.Sprintf(tx("发送前检查 · %s · %s"), p.task.Title, s.runtimeTitle(p.task.Runtime))).FontSize(13).FontWeight(600)
	ui.Text(c, tx("已尝试隐藏常见凭据。请检查新增行、删除行和上下文，移除剩余敏感信息后再发送。")).FontSize(12).TextColor(pal.subtle)
	areaField(c, pal, &p.prompt, btnM, true).Label(tx("待发送内容")).Lines(6, 16).Font(pal.mono)
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if smallButton(c, btnSecondary, tx("返回修改")).Clicked() {
			g.preview, g.err = nil, ""
			return
		}
		if !usableButton(c, btnPrimary, tx("确认发送"), strings.TrimSpace(p.prompt) != "").Clicked() {
			return
		}
		v := s.view(g.ws)
		if s.isRemote() || v == nil || v.ws.Dir != g.dir || v.ws.OwnerName() != workspace.Personal {
			g.err = tx("工作区已经变化，请重新打开")
			return
		}
		task := p.task
		if !s.isRuntimeReady(task.Runtime) {
			g.err = fmt.Sprintf(tx("%s 未就绪，请在设置中更换执行者"), s.runtimeTitle(task.Runtime))
			return
		}
		task.ID = "chat-" + newID()[:16]
		t := s.addTask(v, task)
		s.gitReview = nil
		s.diff = nil
		s.openTask(v, task.ID)
		s.sendWithMode(v, t, p.prompt, "")
	})
}

// A pinned action must not show a switcher for the global default.
func (s *Shell) gitActionModel(c *ui.Context, pal *palette, t *taskView, fit composerFit) int {
	for _, cr := range s.creds {
		if cr.ID != t.meta.GitCredential {
			continue
		}
		cr.Model = t.meta.GitModel
		m, limit := s.runModel(cr)
		fit.chevron = false
		ui.Row(c).Gap(4).AlignItems(ui.Center).Tooltip(fmt.Sprintf(tx("Git 动作指定的模型 · %s · %s"), cr.Label, cr.Model)).Children(func() {
			s.modelChipBody(c, pal, cr, m, fit, false)
		})
		return limit
	}
	ui.Text(c, tx("指定模型不可用")).FontSize(12).TextColor(pal.subtle)
	return 0
}
