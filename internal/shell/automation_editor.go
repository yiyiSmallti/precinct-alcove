package shell

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

type autoEditor struct {
	opts                                                 app.AutomationOptions
	mode, name, cron, zone, once, minute, grace, timeout string
	token, resultURL, hook                               string
	advanced, filters                                    bool
	confirm                                              dangerConfirm
}

type autoChoice struct{ id, label string }

var autoTimes = []autoChoice{{"daily", "每天"}, {"weekly", "每周"}, {"weekdays", "工作日"}, {"hourly", "每小时"}, {"cron", "Cron"}, {"once", "一次性"}, {"event", "事件"}}
var autoSources = []autoChoice{
	{"github.pr_opened", "GitHub 新 PR"}, {"github.pr_merged", "GitHub PR 合并"}, {"github.watch", "盯 PR"}, {"github.review", "GitHub 评审"}, {"github.ci_failed", "GitHub CI 失败"}, {"github.comment", "GitHub 评论"}, {"github.tag", "GitHub 推送标签"}, {"github.issue_opened", "GitHub 新 Issue"},
	{"linear.issue_created", "Linear 新问题"}, {"linear.issue_moved", "Linear 状态变更"}, {"linear.assigned", "Linear 指派给我"}, {"linear.mentioned", "Linear 提及我"}, {"webhook", "本机 Webhook"}, {"file", "文件变化"},
}

func newAutoEditor() autoEditor {
	return autoEditor{mode: "daily", zone: "Local", minute: "00", grace: "720", timeout: "60", opts: app.AutomationOptions{Results: "chat"}}
}

const autoDate = "2006-01-02 15:04"

func (f *autoForm) loadAutoEditor(at app.Automation) {
	f.autoEditor = newAutoEditor()
	f.name, f.opts, f.cron, f.zone, f.hook = at.Name, at.Options, at.Cron, at.TZ, at.HookURL
	if f.zone == "" {
		f.zone = "UTC"
	}
	if f.opts.Results == "" {
		f.opts.Results = "chat"
	}
	if at.Options.TimeoutSeconds > 0 {
		f.timeout = strconv.Itoa(at.Options.TimeoutSeconds)
	}
	if at.Options.GraceMinutes > 0 {
		f.grace = strconv.Itoa(at.Options.GraceMinutes)
	}
	f.day = 1
	f.filters = f.opts.Contains != "" || f.opts.From != "" || f.opts.Except != ""
	if !f.opts.Once.IsZero() {
		loc, err := time.LoadLocation(f.zone)
		if err == nil {
			f.once = f.opts.Once.In(loc).Format(autoDate)
		}
	}
	if f.opts.Event != "" {
		f.mode = "event"
		return
	}
	if f.once != "" {
		f.mode = "once"
		return
	}
	fields := strings.Fields(at.Cron)
	if len(fields) == 5 && strings.Join(fields[1:], " ") == "* * * *" {
		if n, err := atoiField(fields[0]); err == nil && n < 60 {
			f.mode = "hourly"
			f.minute = fmt.Sprintf("%02d", n)
			return
		}
	}
	spec := at.Cron
	if len(fields) == 5 && fields[4] == "1-5" {
		f.mode = "weekdays"
		spec = strings.Join(fields[:4], " ") + " *"
	}
	if d, clock, ok := scheduleOf(spec); ok {
		f.at = clock
		if d >= 0 {
			f.mode, f.day = "weekly", d
		}
	} else {
		f.mode = "cron"
	}
}

func autoRuleWords(at app.Automation) string {
	var f autoForm
	f.loadAutoEditor(at)
	switch f.mode {
	case "event":
		for _, v := range autoSources {
			if v.id == f.opts.Event {
				return tx(v.label) + " " + f.opts.Place + autoSubject(f.opts.Subject)
			}
		}
	case "once":
		return tx("一次性") + " " + f.once + autoZone(f.zone)
	case "hourly":
		return fmt.Sprintf(tx("每小时 %s 分"), f.minute) + autoZone(f.zone)
	case "weekdays":
		return tx("工作日") + " " + f.at + autoZone(f.zone)
	}
	return autoWords(at.Cron, at.TZ)
}

func autoSubject(n string) string {
	if n == "" {
		return ""
	}
	return " · " + n
}

// hasGrace is whether the form asks how late a run may still start. A webhook
// call comes only while Alcove runs, and a one-time run is never too late.
func (f *autoForm) hasGrace() bool {
	return f.mode != "once" && !(f.mode == "event" && f.opts.Event == "webhook")
}

// autoDir is the folder of a workspace as the form shows it.
func (s *Shell) autoDir(ws string) string {
	for _, w := range s.workspaces {
		if w.ID == ws {
			return w.Dir
		}
	}
	return ""
}

func (s *Shell) automationInput(f *autoForm) (app.AutomationInput, error) {
	in := app.AutomationInput{ID: f.id, Bot: f.bot, Name: f.name, Prompt: f.prompt, Workspace: f.ws, TZ: strings.TrimSpace(f.zone), Paused: f.paused, Options: f.opts, Token: f.token, ResultURL: f.resultURL}
	if in.TZ == "" {
		in.TZ = "Local"
	}
	o := &in.Options
	o.Once = time.Time{}
	if f.mode != "event" {
		o.Event, o.Place, o.Subject, o.Contains, o.From, o.Except, o.Project = "", "", "", "", "", "", ""
	}
	if o.Event != "github.pr_opened" && !strings.HasPrefix(o.Event, "linear.") {
		o.IncludeSelf = false
	}
	if !strings.HasPrefix(o.Event, "github.") {
		o.Realtime = false
	}
	if f.mode == "event" {
		o.Precheck = ""
	}
	var err error
	if f.hasGrace() {
		if o.GraceMinutes, err = strconv.Atoi(f.grace); err != nil || o.GraceMinutes < 1 {
			return in, fmt.Errorf("宽限时间请填正整数分钟")
		}
	}
	if o.Precheck != "" {
		in.Folder = s.autoDir(f.ws)
		if o.TimeoutSeconds, err = strconv.Atoi(f.timeout); err != nil || o.TimeoutSeconds < 1 {
			return in, fmt.Errorf("超时请填正整数秒")
		}
	}
	switch f.mode {
	case "event", "once":
		if f.mode == "once" || o.Event == "github.watch" && f.once != "" {
			loc, err := time.LoadLocation(in.TZ)
			if err != nil {
				return in, fmt.Errorf("请填写有效时区")
			}
			when, err := time.ParseInLocation(autoDate, strings.TrimSpace(f.once), loc)
			if err != nil || when.Format(autoDate) != strings.TrimSpace(f.once) {
				return in, fmt.Errorf("请按年-月-日 时:分填写该时区的有效时间")
			}
			o.Once = when
		}
		if o.Event == "github.watch" && strings.TrimSpace(in.Prompt) == "" {
			in.Prompt = "重新读取 PR 的状态、检查结果、合并冲突与待处理评审，说明下一步。"
		}
	case "hourly":
		n, err := atoiField(f.minute)
		if err != nil || n < 0 || n > 59 {
			return in, fmt.Errorf("每小时的分钟数应为 0 到 59")
		}
		in.Cron = fmt.Sprintf("%d * * * *", n)
	case "cron":
		in.Cron = strings.TrimSpace(f.cron)
	default:
		h, m, err := parseClock(strings.TrimSpace(f.at))
		if err != nil {
			return in, fmt.Errorf("几点跑写成 09:00 这样")
		}
		days := "*"
		if f.mode == "weekly" {
			days = strconv.Itoa(f.day)
		} else if f.mode == "weekdays" {
			days = "1-5"
		}
		in.Cron = fmt.Sprintf("%d %d * * %s", m, h, days)
	}
	return in, nil
}

func autoTemplates(c *ui.Context, f *autoForm) {
	button(c, btnSecondary, tx("套用模板")).PopoverMenuButton(func(m *ui.Menu) {
		for _, v := range []struct{ name, prompt, mode, clock, grace string }{
			{"工作日仓库巡检", "检查依赖更新、失败测试、静态检查与高风险改动，按优先级给出建议。", "weekdays", "09:00", "720"},
			{"每周发布评估", "汇总发布阻碍、待合并的风险改动、验证与文档缺口，给出是否发布的建议。", "weekly", "14:00", "1440"},
			{"每日代码审查", "审阅最近一天的变更，标出可能的回归、缺少的测试和需要跟进的文件。", "daily", "16:30", "180"},
			{"每小时维护", "检查最近的构建与测试失败和待处理事项，只汇报需要采取行动的问题。", "hourly", "00:15", "30"},
		} {
			if m.Item(tx(v.name)).Chosen() {
				f.name, f.prompt, f.mode, f.at, f.grace = v.name, v.prompt, v.mode, v.clock, v.grace
				f.minute, f.day = "15", 4
			}
		}
		for _, e := range eventTemplates() {
			if m.Item(tx(e.When) + " · " + tx(e.Task)).Chosen() {
				f.name, f.prompt, f.mode, f.once, f.grace, f.token, f.filters = e.Task, e.Prompt, "event", "", "720", "", false
				f.opts.Event, f.opts.Place, f.opts.Subject, f.opts.Contains, f.opts.From, f.opts.Except, f.opts.Project = e.Event, "", "", "", "", "", ""
				f.opts.IncludeSelf, f.opts.Realtime = false, false
			}
		}
	})
}

func autoChoices(c *ui.Context, pal *palette, key string, current *string, items []autoChoice) bool {
	changed := false
	for _, v := range items {
		on := *current == v.id
		b := chipButton(c, pal, key+v.id, tx(key)+" "+tx(v.label), on)
		b.Children(func() { ui.Text(c, tx(v.label)).FontSize(12).TextColor(inkOr(c.Theme(), !on)) })
		if b.Clicked() && !on {
			*current = v.id
			changed = true
		}
	}
	return changed
}

func (s *Shell) autoTiming(c *ui.Context, pal *palette, f *autoForm) {
	s.formSection(c, pal, tx("什么时候"), func() {
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if autoChoices(c, pal, "什么时候", &f.mode, autoTimes) {
				f.once = ""
				if f.mode == "event" && f.opts.Event == "" {
					f.opts.Event = "github.pr_opened"
				}
			}
		})
		ui.Row(c).Wrap().AlignItems(ui.Center).Gap(4).Children(func() {
			switch f.mode {
			case "event":
				s.autoSource(c, pal, f)
			case "cron":
				textField(c, pal, &f.cron, btnS, true).Label(tx("Cron 表达式")).Placeholder(tx("分 时 日 月 星期，至少间隔 15 分钟")).Grow(1)
			case "hourly":
				textField(c, pal, &f.minute, btnS, true).Label(tx("每小时第几分")).Width(72)
				ui.Text(c, tx("分")).FontSize(12)
			case "once":
				textField(c, pal, &f.once, btnS, true).Label(tx("一次性时间")).Placeholder(tx("年-月-日 时:分")).Width(180)
			default:
				if f.mode == "weekly" {
					for _, d := range []int{1, 2, 3, 4, 5, 6, 0} {
						b := chipButton(c, pal, fmt.Sprint("ad:", d), tx(autoWeekdays[d]), f.day == d)
						b.Children(func() { ui.Text(c, tx(autoWeekdays[d])).FontSize(12) })
						if b.Clicked() {
							f.day = d
						}
					}
				}
				textField(c, pal, &f.at, btnS, true).Label(tx("开始时间")).Width(72)
			}
			if f.mode != "event" {
				ui.Text(c, autoZoneLabel(f.zone)).FontSize(11.5).TextColor(pal.subtle)
			}
		})
		if f.mode == "event" {
			s.autoEvents(c, pal, f)
		}
	})
}

func autoZoneLabel(zone string) string {
	if zone == "Local" {
		return tx("本机时区")
	}
	return zone
}

func (s *Shell) autoSource(c *ui.Context, pal *palette, f *autoForm) {
	o := &f.opts
	label := "选择事件"
	for _, v := range autoSources {
		if o.Event == v.id {
			label = v.label
		}
	}
	smallButton(c, btnSecondary, tx(label)).Label(tx("事件来源")).PopoverMenuButton(func(m *ui.Menu) {
		for _, v := range autoSources {
			if m.Item(tx(v.label)).Radio(v.id == o.Event).Chosen() && v.id != o.Event {
				o.Event, o.Place, o.Subject, o.From, o.Except, o.Project = v.id, "", "", "", "", ""
				o.IncludeSelf, o.Realtime = false, false
				f.once, f.token, f.filters = "", "", false
			}
		}
	})
	hint := "owner/repo"
	switch {
	case o.Event == "webhook":
		return
	case o.Event == "file":
		hint = "相对路径，如 src/*.go 或 **/*.go"
	case o.Event == "github.watch":
		hint = "owner/repo#编号 或 PR 链接"
	case o.Event == "linear.mentioned":
		hint = "团队代号，留空为全部团队"
	case strings.HasPrefix(o.Event, "linear."):
		hint = "团队代号，如 ENG"
	}
	textField(c, pal, &o.Place, btnS, true).Label(tx("监听范围")).Placeholder(tx(hint)).Grow(1).MinWidth(120)
}

func (s *Shell) autoEvents(c *ui.Context, pal *palette, f *autoForm) {
	o := &f.opts
	if o.Event == "webhook" || strings.HasPrefix(o.Event, "linear.") {
		s.formRow(c, pal, tx("凭据"), func() {
			hint := tx("Linear 个人 API 令牌")
			if o.Event == "webhook" {
				hint = tx("签名密钥，至少 16 字节")
			}
			if f.id != "" {
				hint += tx("，留空沿用")
			}
			textField(c, pal, &f.token, btnS, true).Label(tx("事件凭据")).Placeholder(hint).Password()
			if o.Event == "webhook" {
				url := f.hook
				if url == "" {
					url = tx("保存后在列表中查看本机地址")
				}
				ui.Text(c, url).FontSize(12).Selectable()
				ui.Text(c, tx("POST 请求头 X-Alcove-Timestamp 填 Unix 秒，X-Alcove-Signature 填 HMAC-SHA256 十六进制签名，签名内容为「时间戳.原始正文」，有效期 5 分钟。")).FontSize(11.5).TextColor(pal.subtle).Selectable()
			}
		})
	}
	s.formRow(c, pal, tx("过滤条件"), func() {
		ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
			if o.Event != "file" && o.Event != "github.tag" {
				textField(c, pal, &o.Subject, btnS, true).Label(tx("事件对象")).Placeholder(tx("PR 编号或问题标识")).Width(160)
			}
			textField(c, pal, &o.Contains, btnS, true).Label(tx("包含文本")).Placeholder(tx("包含文本，不区分大小写")).Grow(1)
			if o.Event != "file" && o.Event != "github.tag" {
				if smallButton(c, btnGhost, tx("人员筛选")).Clicked() {
					f.filters = !f.filters
				}
			}
		})
		if strings.HasPrefix(o.Event, "linear.") {
			textField(c, pal, &o.Project, btnS, true).Label(tx("Linear 项目")).Placeholder(tx("可选项目名称或 ID，多个用逗号分隔"))
		}
		if f.filters {
			ui.Row(c).Gap(4).Children(func() {
				textField(c, pal, &o.From, btnS, true).Label(tx("仅来自")).Placeholder(tx("仅来自，逗号分隔")).Grow(1)
				textField(c, pal, &o.Except, btnS, true).Label(tx("排除")).Placeholder(tx("排除，逗号分隔")).Grow(1)
			})
		}
		switch o.Event {
		case "github.pr_opened":
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				toggle(c, &o.IncludeSelf).Label(tx("包括我自己新建的 PR"))
				ui.Text(c, tx("包括我自己（gh 登录的账号）新建的 PR")).FontSize(12).TextColor(pal.subtle)
			})
		case "linear.issue_created", "linear.issue_moved", "linear.assigned", "linear.mentioned":
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				toggle(c, &o.IncludeSelf).Label(tx("包括我自己"))
				ui.Text(c, tx("包括我自己（Linear 令牌对应的账号）做的操作")).FontSize(12).TextColor(pal.subtle)
			})
		case "github.comment", "github.review", "github.issue_opened", "github.watch":
			ui.Text(c, tx("gh 登录的账号自己的操作不会触发，避免任务回复后再次启动自己。")).FontSize(11.5).TextColor(pal.subtle)
		case "file":
			ui.Text(c, tx("任务运行期间不会再次启动；运行结束时产生的新改动会并入基线，不会再次触发。")).FontSize(11.5).TextColor(pal.subtle)
		}
		if strings.HasPrefix(o.Event, "linear.") && !o.IncludeSelf {
			ui.Text(c, tx("Linear 里你自己账号做的改动不会触发，避免任务修改问题后再次启动自己。")).FontSize(11.5).TextColor(pal.subtle)
		}
		if o.Event == "github.watch" {
			ui.Text(c, tx("评审、评论、全部检查结束、冲突、合并或关闭时运行一次，默认两小时后兜底。")).FontSize(11.5).TextColor(pal.subtle)
			textField(c, pal, &f.once, btnS, true).Label(tx("截止时间")).Placeholder(tx("可选截止时间，年-月-日 时:分"))
		}
		autoChecking(c, pal, o)
	})
}

func (s *Shell) autoSettings(c *ui.Context, pal *palette, f *autoForm) {
	s.formSection(c, pal, tx("运行设置"), func() {
		o := &f.opts
		ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			label := "执行者、环境与结果"
			if f.mode == "event" && f.hasGrace() {
				label = "宽限、执行者、环境与结果"
			} else if f.mode != "event" {
				label = "时区、宽限、前置检查与执行设置"
			}
			if f.advanced {
				label = "收起设置"
			}
			if smallButton(c, btnSecondary, tx(label)).Clicked() {
				f.advanced = !f.advanced
			}
			if !f.advanced {
				text := tx("交给 Bot")
				if o.Runtime != "" {
					text = o.Runtime
				}
				if o.Worktree {
					text += tx(" · 独立副本")
				}
				if o.Model != "" {
					text += " · " + o.Model
				}
				if o.Precheck != "" && f.mode != "event" {
					text += tx(" · 有前置检查")
				}
				if o.Results == "webhook" {
					text += tx(" · 发送到 Webhook")
				} else if o.Results == "notify" {
					text += tx(" · 通知")
				}
				ui.Text(c, text).FontSize(12).TextColor(pal.subtle)
			}
		})
		if f.advanced {
			s.autoAdvanced(c, pal, f)
		}
	})
}

// autoAdvanced is the part of 运行设置 that is folded away.
func (s *Shell) autoAdvanced(c *ui.Context, pal *palette, f *autoForm) {
	o := &f.opts
	if f.mode != "event" || o.Event == "github.watch" {
		s.formRow(c, pal, tx("时区"), func() {
			ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				textField(c, pal, &f.zone, btnS, true).Label(tx("时区")).Placeholder(tx("Local 或 Asia/Shanghai")).Width(180)
				if f.mode != "once" && f.mode != "event" {
					ui.Text(c, tx("错过后")).FontSize(12)
					textField(c, pal, &f.grace, btnS, true).Label(tx("宽限分钟")).Width(72)
					ui.Text(c, tx("分钟内补跑一次")).FontSize(12)
				}
			})
		})
	}
	if f.mode == "event" && f.hasGrace() {
		s.formRow(c, pal, tx("错过宽限"), func() {
			ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx("发生后")).FontSize(12)
				textField(c, pal, &f.grace, btnS, true).Label(tx("宽限分钟")).Width(72)
				ui.Text(c, tx("分钟内仍会处理，更早的只记入历史")).FontSize(12)
			})
		})
	}
	if f.mode != "event" {
		s.formRow(c, pal, tx("前置检查"), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				textField(c, pal, &o.Precheck, btnS, true).Label(tx("前置检查命令")).Placeholder(tx("仅定时运行，退出码为 0 时继续")).Grow(1)
				textField(c, pal, &f.timeout, btnS, true).Label(tx("超时秒数")).Width(72)
				ui.Text(c, tx("秒超时")).FontSize(12)
			})
			if o.Precheck != "" {
				ui.Text(c, tx("命令会在原文件夹以本机权限自动执行，请只填写可信命令，不要写入密钥。文件夹更换后需重新保存确认。")).FontSize(12).TextColor(c.Theme().Danger)
				if dir := s.autoDir(f.ws); dir != "" {
					ui.Text(c, fmt.Sprintf(tx("执行位置：%s"), dir)).FontSize(12).TextColor(pal.subtle).Selectable()
				}
			}
		})
	}
	s.autoExecutor(c, pal, f)
	s.formRow(c, pal, tx("结果去处"), func() {
		ui.Row(c).Gap(4).Wrap().Children(func() {
			autoChoices(c, pal, "结果", &o.Results, []autoChoice{{"chat", "对话"}, {"notify", "系统通知"}, {"webhook", "Webhook"}})
		})
		if o.Results == "webhook" {
			textField(c, pal, &f.resultURL, btnS, true).Label(tx("结果地址")).Placeholder(tx("发送运行结果的 HTTPS 地址，编辑时留空沿用")).Password()
		}
	})
}

func (s *Shell) autoExecutor(c *ui.Context, pal *palette, f *autoForm) {
	o := &f.opts
	s.formRow(c, pal, tx("执行者"), func() {
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			label := tx("交给 Bot")
			if o.Runtime != "" {
				label = o.Runtime
			}
			smallButton(c, btnSecondary, label).Label(tx("执行者")).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(tx("交给 Bot")).Radio(o.Runtime == "").Chosen() {
					o.Runtime, o.Credential, o.Model, o.Effort, o.Worktree = "", "", "", "", false
				}
				for _, v := range s.readyRuntimes() {
					if m.Item(s.runtimeTitle(v.Kind)).Radio(o.Runtime == v.Kind).Chosen() {
						o.Runtime = v.Kind
						o.Credential, o.Model, o.Effort = "", "", ""
					}
				}
			})
			if o.Runtime == "" {
				return
			}
			for _, v := range s.runtimeList() {
				if v.Kind == o.Runtime && v.Mode == "native" {
					return
				}
			}
			model := tx("默认模型")
			if o.Model != "" {
				model = o.Model
			}
			smallButton(c, btnSecondary, model).Label(tx("模型")).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(tx("默认模型")).Radio(o.Model == "").Chosen() {
					o.Model, o.Credential, o.Effort = "", "", ""
				}
				for _, cr := range s.creds {
					for _, id := range app.BotModelChoices(cr) {
						if m.Item(cr.Label + " · " + id).Radio(o.Credential == cr.ID && o.Model == id).Chosen() {
							o.Credential, o.Model, o.Effort = cr.ID, id, ""
						}
					}
				}
			})
			for _, cr := range s.creds {
				if o.Credential != cr.ID {
					continue
				}
				levels := s.App.ModelInfo(cr, o.Model).Efforts
				if len(levels) == 0 {
					break
				}
				label := tx("默认强度")
				if o.Effort != "" {
					label = effortName(o.Effort)
				}
				smallButton(c, btnSecondary, label).Label(tx("思考强度")).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(tx("默认强度")).Radio(o.Effort == "").Chosen() {
						o.Effort = ""
					}
					for _, level := range levels {
						if m.Item(effortName(level)).Radio(o.Effort == level).Chosen() {
							o.Effort = level
						}
					}
				})
			}
		})
	})
	if o.Runtime != "" {
		s.formRow(c, pal, tx("环境"), func() {
			ui.Row(c).Gap(4).Wrap().Children(func() {
				mode := "folder"
				if o.Worktree {
					mode = "copy"
				}
				autoChoices(c, pal, "环境", &mode, []autoChoice{{"folder", "原文件夹"}, {"copy", "每次新建独立副本"}})
				o.Worktree = mode == "copy"
			})
			ui.Text(c, tx("在指定项目直接新建执行者会话，所选 Bot 接收对话结果。")).FontSize(11.5).TextColor(pal.subtle)
		})
	}
}
