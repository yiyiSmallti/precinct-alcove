package shell

// The 自动化 page: every bot's schedule triggers in one list, the ones that
// failed on top, then the ones turned on, then the paused ones folded away.
// Each row is the trigger's name, when it runs in words, the bot it is given
// to, the last seven runs as bars, how the last one went, its actions and its
// switch; a click on the row opens it. The form takes the page over while it
// is open, with its ways out in a bar that does not scroll.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
)

// PageAutomations is the sidebar's 自动化 page.
const PageAutomations = "automations"

// icClock is a schedule's mark.
var icClock = icon(`<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/>`)

// autoWeekdays are the week's days as a weekly form names them, Sunday
// first as cron counts them.
var autoWeekdays = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// autoReload is how stale the page's copy of the automations may be before
// a frame reads them again: a run changes a row's bars, and a trigger fired
// on another device changes the list.
const autoReload = 2 * time.Second

// automationsUI is the page's state: what it last read, the form open on it,
// and what the owner put aside.
type automationsUI struct {
	history  *autoHistory
	list     []app.Automation
	contacts []app.Contact
	loading  bool
	again    bool
	read     time.Time // when the list was last read
	// editing is the open form; nil while it is closed.
	editing *autoForm
	// filter is the bot whose automations show; "" is every bot's.
	filter string
	// pausedOpen shows the paused ones.
	pausedOpen bool
	// aside are the failures the owner put aside, by "bot/id".
	aside map[string]bool
	// err is why the last change or run did not go through, note that a run
	// was handed over.
	err, note string
	// starting are the automations 立即运行 is handing over, by "bot/id", so
	// that a second click does not make a second run.
	starting map[string]bool
}

// autoForm is the new-automation form, or one being edited.
type autoForm struct {
	autoEditor
	id     string // "" while it is a new one
	bot    string
	prompt string
	ws     string
	day    int    // the weekday of a weekly one, as cron counts it
	at     string // "09:00"
	paused bool
	busy   bool
	err    string
}

// maybeLoadAutomations reads the automations again when the page's copy is
// stale, and once when it opens.
func (s *Shell) maybeLoadAutomations() {
	if s.App == nil {
		return
	}
	if !s.autos.loading && (s.autos.read.IsZero() || time.Since(s.autos.read) > autoReload) {
		s.loadAutomations()
	}
}

// loadAutomations reads the automations and the contacts (the form hands one
// to a bot) in the background.
func (s *Shell) loadAutomations() {
	if s.App == nil {
		return
	}
	if s.autos.loading {
		s.autos.again = true
		return
	}
	s.autos.loading = true
	go func() {
		list := s.App.Automations()
		contacts := s.App.AutomationContacts()
		s.post(func() {
			s.autos.list, s.autos.contacts, s.autos.read = list, contacts, time.Now()
			s.autos.loading = false
			s.reloadAutoHistory()
			if s.autos.again {
				s.autos.again = false
				s.loadAutomations()
			}
		})
	}()
}

// openAutomationsPage shows the page, with a fresh list.
func (s *Shell) openAutomationsPage() {
	s.page = PageAutomations
	s.autos.read = time.Time{}
	s.loadAutomations()
}

// newAutomation opens the form for a new automation, given to bot.
func (s *Shell) newAutomation(bot string) {
	if bot == "" {
		bot = s.defaultAutomationBot()
	}
	ws := ""
	if v := s.view(s.curWS); v != nil {
		ws = v.ws.ID
	}
	s.autos.err, s.autos.note = "", ""
	s.autos.editing = &autoForm{autoEditor: s.newAutoDefaults(), bot: bot, ws: ws, at: "09:00", day: 1}
}

// editAutomation opens the form on an automation the list shows.
func (s *Shell) editAutomation(at app.Automation) {
	s.autos.err, s.autos.note = "", ""
	s.autos.editing = formOf(at)
}

// formOf is the form filled in from an automation.
func formOf(at app.Automation) *autoForm {
	f := &autoForm{id: at.ID, bot: at.Bot, prompt: at.Prompt, ws: at.Workspace, at: "09:00", paused: at.Paused}
	if at.Prompt == "" {
		f.prompt = at.Name
	}
	f.loadAutoEditor(at)
	return f
}

// defaultAutomationBot is the bot a new automation goes to: the first one
// the page may hand work to, Index when she is the only one.
func (s *Shell) defaultAutomationBot() string {
	for _, c := range s.autos.contacts {
		return c.ID
	}
	return ""
}

// automationContact is a contact of the page's copy, if it is still there.
func (s *Shell) automationContact(id string) (app.Contact, bool) {
	for _, c := range s.autos.contacts {
		if c.ID == id {
			return c, true
		}
	}
	return app.Contact{ID: id, Name: id}, false
}

// automationBotName is the name of a bot of the page's copy.
func (s *Shell) automationBotName(id string) string {
	c, _ := s.automationContact(id)
	return c.Name
}

// automationsView is the page.
func (s *Shell) automationsView(c *ui.Context, pal *palette) {
	t := c.Theme()
	s.maybeLoadAutomations()
	if s.autos.editing != nil {
		s.automationForm(c, pal)
		return
	}
	enabled, _ := s.automationCounts()
	pageHeader(c, pal, head{mark: func() { headIcon(c, icClock) }, title: tx("自动化"), actions: func() {
		ui.Text(c, txn("%d 个启用", enabled)).FontSize(12).TextColor(t.TextMuted)
		if button(c, btnPrimary, tx("新建")).Clicked() {
			s.newAutomation("")
		}
	}})
	shown := s.shownAutomations()
	pageColumn(c, pal, "", "", func() {
		s.automationNews(c)
		if len(s.autos.list) == 0 {
			if s.autos.loading {
				ui.Text(c, tx("正在读这台设备上的自动化…")).FontSize(13).TextColor(t.TextMuted).Padding(20, 2)
				return
			}
			emptyState(c, icClock, t.Accent, tx("还没有自动化"), tx("按时间或事件启动任务，完成后把结果送到对话、通知或 Webhook。"), func() {
				if button(c, btnPrimary, tx("新建自动化")).Clicked() {
					s.newAutomation("")
				}
			})
			return
		}
		s.automationFilters(c, pal)
		if len(shown) == 0 {
			ui.Text(c, tx("这个 bot 还没有自动化。")).FontSize(13).TextColor(t.TextMuted).Padding(12, 2)
			return
		}
		var on, off []app.Automation
		for _, at := range shown {
			if at.Paused {
				off = append(off, at)
			} else {
				on = append(on, at)
			}
		}
		ui.Column(c).Key("auto-sections").Children(func() {
			if failed := s.automationFailures(shown); len(failed) > 0 {
				splitSection(c, pal, "failed", tx("需要关注"), len(failed), func() {
					for i, at := range failed {
						s.automationFailedRow(c, pal, at, i == 0)
					}
				})
			}
			if len(on) > 0 {
				splitSection(c, pal, "on", tx("启用中"), len(on), func() {
					for i, at := range on {
						s.automationRow(c, pal, at, i == 0)
					}
				})
			}
			if len(off) > 0 {
				s.pausedSection(c, pal, off)
			}
		})
	})
}

// automationNews says what came of the last change or run.
func (s *Shell) automationNews(c *ui.Context) {
	if s.autos.err != "" {
		ui.Text(c, s.autos.err).FontSize(12).TextColor(c.Theme().Danger).Selectable()
	}
	if s.autos.note != "" {
		ui.Text(c, s.autos.note).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
	}
}

// automationCounts is how many automations are on and how many are paused.
func (s *Shell) automationCounts() (on, off int) {
	for _, at := range s.autos.list {
		if at.Paused {
			off++
		} else {
			on++
		}
	}
	return on, off
}

// shownAutomations are the automations the filter lets through.
func (s *Shell) shownAutomations() []app.Automation {
	if s.autos.filter == "" {
		return s.autos.list
	}
	var out []app.Automation
	for _, at := range s.autos.list {
		if at.Bot == s.autos.filter {
			out = append(out, at)
		}
	}
	return out
}

// automationFailures are the automations whose last run failed and that the
// owner has not put aside.
func (s *Shell) automationFailures(list []app.Automation) []app.Automation {
	var out []app.Automation
	for _, at := range list {
		if at.Failed == nil || s.autos.aside[at.Bot+"/"+at.ID] {
			continue
		}
		out = append(out, at)
	}
	return out
}

// pausedSection is the paused automations, folded into one line of their
// names until it is clicked: the whole section is the target while it is
// shut, and 收起 shuts it again.
func (s *Shell) pausedSection(c *ui.Context, pal *palette, off []app.Automation) {
	title := tx("已暂停")
	if s.autos.pausedOpen {
		splitSection(c, pal, "off", title, len(off), func() {
			for i, at := range off {
				s.automationRow(c, pal, at, i == 0)
			}
			ui.Row(c).Padding(4, 0, 0).Justify(ui.End).Children(func() {
				if smallButton(c, btnGhost, tx("收起")).Label(tx("收起已暂停")).Clicked() {
					s.autos.pausedOpen = false
				}
			})
		})
		return
	}
	names := make([]string, len(off))
	for i, at := range off {
		names[i] = at.Name
	}
	sec := splitSection(c, pal, "off", title, len(off), func() {
		ui.Row(c).MinHeight(pal.boardRowH).Padding(4, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, strings.Join(names, " · ")).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Icon(c, icChevron).Size(14, 14).TextColor(pal.subtle).Shrink(0)
		})
	}).Cursor(ui.CursorPointer).Focusable().Label(title).Transition(fade)
	if sec.Hovered() {
		sec.Background(pal.hover)
	}
	if sec.Clicked() {
		s.autos.pausedOpen = true
	}
}

// automationFilters are the bots by name, one per bot that has an
// automation, to show only that bot's.
func (s *Shell) automationFilters(c *ui.Context, pal *palette) {
	type who struct {
		id   string
		name string
	}
	var list []who
	seen := map[string]bool{}
	for _, at := range s.autos.list {
		if seen[at.Bot] {
			continue
		}
		seen[at.Bot] = true
		list = append(list, who{at.Bot, at.BotName})
	}
	if len(list) < 2 {
		return
	}
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if filterPill(c, pal, "af:", tx("全部"), s.autos.filter == "") {
			s.autos.filter = ""
		}
		for _, w := range list {
			on := s.autos.filter == w.id
			if filterPill(c, pal, "af:"+w.id, w.name, on) {
				s.autos.filter = w.id
				if on {
					s.autos.filter = ""
				}
			}
		}
	})
}

// inkOr is the text color, faint when muted.
func inkOr(t *ui.Theme, muted bool) ui.Color {
	if muted {
		return t.TextMuted
	}
	return t.Text
}

// autoSwitchLabel is what the switch of a row is called: it says what the
// click would do, so it reads 暂停 for the automation that runs.
func autoSwitchLabel(name string, on bool) string {
	if on {
		return tx("暂停 ") + name
	}
	return tx("启用 ") + name
}

// automationRow is one automation: a click on it opens the form, its actions
// and its switch stand at the right.
func (s *Shell) automationRow(c *ui.Context, pal *palette, at app.Automation, first bool) {
	t := c.Theme()
	// The switch is the automation being on, which is its schedule not being
	// paused: bound to Paused itself, an automation that runs drew as off.
	on := !at.Paused
	row := lineRow(c, pal, "auto:"+at.Bot+"/"+at.ID, first).Cursor(ui.CursorPointer).Focusable().Label(tx("编辑 ") + at.Name)
	row.Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, at.Name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").Tooltip(at.Name)
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				// The rule keeps its room and the rest gives way: when it runs
				// is what the row is read for.
				rule := autoRuleWords(at)
				ui.Text(c, rule).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0).MaxWidth(176).Ellipsis("…").Margin(0, 4, 0, 0).Tooltip(rule)
				if ct, ok := s.automationContact(at.Bot); ok {
					s.botPicture(c, ct, 12)
				}
				about := at.BotName
				if at.WorkspaceName != "" {
					about += " · " + at.WorkspaceName
				}
				if words := autoCheckWords(at.Check); words != "" {
					about += " · " + words
				}
				ui.Text(c, about).FontSize(11.5).TextColor(pal.subtle).SingleLine().MinWidth(0).Shrink(1).Ellipsis("…").Tooltip(about)
			})
		})
		runBars(c, pal, at.Runs)
		ui.Column(c).Width(72).Shrink(0).Gap(2).AlignItems(ui.End).Children(func() {
			when, word, tone := autoOutcome(pal, t, at)
			ui.Text(c, when).FontSize(12).TextColor(t.TextMuted).FontFeatures("tnum").SingleLine()
			if word != "" {
				ui.Text(c, word).FontSize(11.5).TextColor(tone).SingleLine()
			}
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
			key := at.Bot + "/" + at.ID
			if smallUsableButton(c, btnGhost, tx("立即运行"), !s.autos.starting[key]).Label(tx("立即运行 ") + at.Name).Tooltip(tx("现在跑一次，跳过前置检查")).Clicked() {
				s.runAutomation(at)
			}
			if smallButton(c, btnGhost, tx("历史")).Tooltip(tx("查看运行历史")).Clicked() {
				s.toggleAutoHistory(at)
			}
			if smallButton(c, btnGhost, tx("编辑")).Tooltip(tx("编辑 ") + at.Name).Clicked() {
				s.editAutomation(at)
			}
		})
		if toggle(c, &on).Label(autoSwitchLabel(at.Name, on)).Shrink(0).Changed() {
			s.setAutomationPaused(at, !on)
		}
	})
	if row.Clicked() {
		s.editAutomation(at)
	}
	s.autoRunDetails(c, pal, at)
}

// autoOutcome is when an automation last ran and how that went, or when it
// runs next for one that has not run yet.
func autoOutcome(pal *palette, t *ui.Theme, at app.Automation) (when, word string, tone ui.Color) {
	when, tone = autoWhen(at.Last, at.Next, at.Paused), pal.subtle
	switch {
	case !at.Last.IsZero() && len(at.Runs) > 0:
		state := at.Runs[len(at.Runs)-1].State
		word = autoStateWord(state)
		if state == board.Failed {
			tone = t.Danger
		}
	case at.Last.IsZero() && !at.Next.IsZero():
		word = tx("下次")
	}
	return when, word, tone
}

// automationFailedRow is an automation whose last run failed: what it was,
// why it stopped, and the way to fix it.
func (s *Shell) automationFailedRow(c *ui.Context, pal *palette, at app.Automation, first bool) {
	t := c.Theme()
	f := at.Failed
	row := lineRow(c, pal, "auto-fail:"+at.Bot+"/"+at.ID, first).Cursor(ui.CursorPointer).Focusable().Label(tx("编辑 ") + at.Name)
	row.Children(func() {
		if ct, ok := s.automationContact(at.Bot); ok {
			s.botPicture(c, ct, 22)
		}
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, at.Name).FontSize(13).FontWeight(600).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Tooltip(at.Name)
				markTag(c, pal, t.Danger, tx("没跑成"))
				about := autoRuleWords(at) + " · " + at.BotName
				ui.Text(c, about).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Tooltip(about)
				ui.Text(c, autoWhen(f.At, time.Time{}, true)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			})
			if f.Remark != "" {
				ui.Text(c, tx(f.Remark)).FontSize(12).TextColor(t.TextMuted).MaxLines(2).LineHeight(1.45)
			}
		})
		ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			if smallButton(c, btnSecondary, tx("去修复")).Clicked() {
				s.openBotPage(at.BotHome, at.Bot)
			}
			if smallButton(c, btnGhost, tx("已读")).Tooltip(tx("把这次失败放到一边")).Clicked() {
				if s.autos.aside == nil {
					s.autos.aside = map[string]bool{}
				}
				s.autos.aside[at.Bot+"/"+at.ID] = true
			}
		})
	})
	if row.Clicked() {
		s.editAutomation(at)
	}
}

// openBotPage opens a bot's conversation, where its settings and its skills
// are fixed.
func (s *Shell) openBotPage(home, id string) {
	if home == "" {
		for _, c := range s.autos.contacts {
			if c.ID == id {
				home = c.Home
			}
		}
	}
	if home == "" {
		s.notice = tx("不知道这个 bot 在哪台设备上，打不开它的页面")
		return
	}
	s.page = botPage(home, id)
}

// setAutomationPaused turns an automation's schedule on or off, then reads
// the list again.
func (s *Shell) setAutomationPaused(at app.Automation, paused bool) {
	go func() {
		err := s.App.SetAutomationPaused(at.Bot, at.ID, paused)
		s.post(func() {
			if err != nil {
				s.autos.err = tx("没能改这条：") + describe(err)
			} else {
				s.autos.err = ""
			}
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}

// automationForm is the new-automation form on a page of its own: 交给,
// 做什么, 什么时候, 在哪 and how it runs, with the ways out (先试跑一次, 取消,
// 保存) in a bar under it that stays put while the form scrolls.
func (s *Shell) automationForm(c *ui.Context, pal *palette) {
	t := c.Theme()
	f := s.autos.editing
	title := tx("新自动化")
	if f.id != "" {
		title = tx("改自动化")
	}
	shut := func() { s.autos.editing = nil }
	pageHeader(c, pal, head{
		mark:    func() { headIcon(c, icClock) },
		parents: []crumb{{label: tx("自动化"), open: shut}},
		title:   title,
		actions: func() {
			if f.id == "" {
				autoTemplates(c, f)
			} else if usableButton(c, btnDanger, tx("删除"), !f.busy).Label(tx("删除这条自动化")).Clicked() {
				s.askDeleteAutomation(f)
			}
		},
	})
	pageColumn(c, pal, "", "", func() {
		ui.Column(c).Children(func() {
			s.formSection(c, pal, tx("交给"), func() {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, ct := range s.autos.contacts {
						on := f.bot == ct.ID
						b := chipButton(c, pal, "ab:"+ct.ID, tx("交给 ")+ct.Name, on)
						b.Children(func() {
							s.botPicture(c, ct, 14)
							ui.Text(c, ct.Name).FontSize(12).TextColor(inkOr(t, !on))
						})
						if f.id != "" && !on {
							b.Disabled(true)
						} else if b.Clicked() {
							f.bot = ct.ID
						}
					}
				})
			})
			s.formSection(c, pal, tx("做什么"), func() {
				areaField(c, pal, &f.prompt, btnM, true).Label(tx("做什么")).Lines(3, 8)
				s.formRow(c, pal, tx("名称"), func() {
					textField(c, pal, &f.name, btnS, true).Label(tx("自动化名称")).Placeholder(tx("留空使用任务首行"))
				})
			})
			s.autoTiming(c, pal, f)
			s.formSection(c, pal, tx("在哪"), func() {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, w := range s.workspaces {
						on := f.ws == w.ID
						b := chipButton(c, pal, "aw:"+w.ID, tx("在哪 ")+s.wsName(w), on)
						b.Children(func() { ui.Text(c, s.wsName(w)).FontSize(12).TextColor(inkOr(t, !on)) })
						if b.Clicked() {
							f.ws = w.ID
						}
					}
					on := f.ws == ""
					b := chipButton(c, pal, "aw:", tx("在哪 由 bot 选"), on)
					b.Children(func() { ui.Text(c, tx("由 bot 选设备")).FontSize(12).TextColor(inkOr(t, !on)) })
					if b.Clicked() {
						f.ws = ""
					}
				})
			})
			s.autoSettings(c, pal, f)
		})
	})
	s.automationFormBar(c, pal, f, shut)
}

// automationFormBar is the form's ways out, and what stands in the way of
// them: it does not scroll, so an error is seen wherever the form is.
func (s *Shell) automationFormBar(c *ui.Context, pal *palette, f *autoForm, shut func()) {
	ui.Column(c).Shrink(0).Padding(12, 40).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(8).Children(func() {
			s.automationNews(c)
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12).TextColor(c.Theme().Danger).Selectable()
			}
			// Keyed: a line of news coming in over it between a press and its
			// release must not take the click from 取消 or 保存.
			ui.Row(c).Key("auto-ways-out").Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnSecondary, tx("先试跑一次"), !f.busy).Clicked() {
					s.tryAutomation(f)
				}
				hint := tx("试跑会跳过前置检查，按当前设置投递结果。")
				ui.Text(c, hint).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0).Tooltip(hint)
				if button(c, btnSecondary, tx("取消")).Tooltip(tx("关闭表单")).Clicked() {
					shut()
				}
				key := f.opts.Precheck + "\x00" + f.ws + "\x00" + s.autoDir(f.ws)
				confirm := f.opts.Precheck != "" && f.mode != "event"
				label := tx("保存")
				if confirm && f.confirm.waiting(key) {
					label = tx("确认自动执行命令并保存")
				}
				if usableButton(c, btnPrimary, label, !f.busy).Clicked() && (!confirm || f.confirm.press(key)) {
					s.saveAutomation(f)
				}
			})
		})
	})
}

// formSection is one part of the form: its name at the left, its controls at
// the right, a hairline before the next.
func (s *Shell) formSection(c *ui.Context, pal *palette, title string, body func()) {
	splitSection(c, pal, "auto:"+title, title, -1, func() {
		ui.Column(c).Padding(4, 0).Gap(12).Children(body)
	})
}

// autoLabelW is the column the names of a section's own rows stand in.
const autoLabelW float32 = 72

// formRow is one row inside a section of the form: its name at the left, its
// control at the right.
func (s *Shell) formRow(c *ui.Context, pal *palette, label string, body func()) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Width(autoLabelW).Shrink(0).Padding(4, 0, 0).Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		})
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(body)
	})
}

// saveAutomation writes the form's automation to its bot.
func (s *Shell) saveAutomation(f *autoForm) {
	in, err := s.automationInput(f)
	if err != nil {
		f.err = tx(err.Error())
		return
	}
	f.busy, f.err = true, ""
	go func() {
		_, err := s.App.SaveAutomation(in)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			if s.autos.editing == f {
				s.autos.editing = nil
			}
			s.autos.err, s.autos.note = "", ""
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}

// tryAutomation runs the form's automation once now, without saving it.
func (s *Shell) tryAutomation(f *autoForm) {
	f.busy, f.err = true, ""
	s.startAutomation(f, func(err string) { f.busy, f.err = false, err })
}

// runAutomation is tryAutomation for an automation of the list as it is
// saved.
func (s *Shell) runAutomation(at app.Automation) {
	key := at.Bot + "/" + at.ID
	if s.autos.starting == nil {
		s.autos.starting = map[string]bool{}
	}
	s.autos.starting[key] = true
	s.startAutomation(formOf(at), func(err string) {
		delete(s.autos.starting, key)
		s.autos.err = err
	})
}

// startAutomation hands one run of f to its bot; done hears why it did not
// start, "" when it did.
func (s *Shell) startAutomation(f *autoForm, done func(err string)) {
	s.autos.note = ""
	in, err := s.automationInput(f)
	if err != nil {
		done(tx(err.Error()))
		return
	}
	go func() {
		card, err := s.App.TryAutomation(context.Background(), in)
		s.post(func() {
			if err != nil {
				done(describe(err))
				return
			}
			done("")
			s.autos.note = fmt.Sprintf(tx("已经交给 %s 试跑一次，任务在「看板」里。"), s.automationBotName(card.Assignee))
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}

// runBars is an automation's last runs, oldest first, seven slots wide: a
// green bar for a run that finished, 朱砂 for one that failed, and the faint
// gray of a run still going or cut off. A slot with no run is the faintest
// tick, so that the row's width does not move as runs come.
func runBars(c *ui.Context, pal *palette, runs []app.AutoRun) {
	t := c.Theme()
	const slots = 7
	ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		start := len(runs) - slots
		for i := 0; i < slots; i++ {
			n := start + i
			col := pal.subtle.Alpha(0.28)
			top := float32(6)
			if n >= 0 && n < len(runs) {
				switch runs[n].State {
				case board.Done:
					col, top = pal.done, 14
				case board.Failed:
					col, top = t.Danger, 14
				default:
					col, top = pal.subtle.Alpha(0.55), 14
				}
			}
			// design-value: 胶囊: 半径是宽度的一半
			ui.Box(c).Width(3).Height(top).Radius(1.5).Background(col).AlignSelf(ui.Center)
		}
	})
}

// autoWords says when an automation runs, in the words of the page: 每天
// 09:00, 周五 17:00, and the rule itself for anything the form cannot write.
func autoWords(spec, tz string) string {
	day, clock, ok := scheduleOf(spec)
	if !ok {
		words := strings.Join(strings.Fields(spec), " ")
		return words + autoZone(tz)
	}
	if day < 0 {
		return tx("每天 ") + clock + autoZone(tz)
	}
	return tx(autoWeekdays[day]) + " " + clock + autoZone(tz)
}

// autoZone names the time zone of a rule that is not the device's own.
func autoZone(tz string) string {
	if tz == "" || tz == time.Local.String() {
		return ""
	}
	return fmt.Sprintf(tx("（%s）"), tz)
}

// scheduleOf reads the two rules the form writes: a daily one (day -1) and
// a weekly one, with its weekday and the clock as "09:00".
func scheduleOf(spec string) (day int, clock string, ok bool) {
	fields := strings.Fields(spec)
	if len(fields) != 5 || fields[2] != "*" || fields[3] != "*" {
		return 0, "", false
	}
	min, err1 := atoiField(fields[0])
	hour, err2 := atoiField(fields[1])
	if err1 != nil || err2 != nil || min < 0 || min > 59 || hour < 0 || hour > 23 {
		return 0, "", false
	}
	clock = fmt.Sprintf("%02d:%02d", hour, min)
	switch {
	case fields[4] == "*":
		return -1, clock, true
	case len(fields[4]) == 1 && fields[4] >= "0" && fields[4] <= "7":
		d := int(fields[4][0] - '0')
		if d == 7 {
			d = 0
		}
		return d, clock, true
	}
	return 0, "", false
}

// atoiField reads a cron field that must be one number.
func atoiField(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, fmt.Errorf("空")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("不是一个数")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

// parseClock reads "9:05" or "09:05" as hour and minute.
func parseClock(s string) (hour, min int, err error) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, 0, fmt.Errorf("缺分钟")
	}
	if hour, err = atoiField(strings.TrimSpace(h)); err != nil || hour < 0 || hour > 23 {
		return 0, 0, fmt.Errorf("小时不对")
	}
	if len(m) != 2 {
		return 0, 0, fmt.Errorf("分钟要两位")
	}
	if min, err = atoiField(m); err != nil || min < 0 || min > 59 {
		return 0, 0, fmt.Errorf("分钟不对")
	}
	return hour, min, nil
}

// autoWhen says when an automation last ran, or when it runs next: 今天
// 09:00, 昨天 09:00, 12-03 09:00, and 还没跑过 for one that never has.
func autoWhen(last, next time.Time, paused bool) string {
	at := last
	if at.IsZero() || (!paused && !next.IsZero() && at.IsZero()) {
		at = next
	}
	if at.IsZero() {
		if paused {
			return tx("已暂停")
		}
		return tx("还没跑过")
	}
	at = at.Local()
	now := time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	clock := at.Format("15:04")
	switch {
	case !at.Before(today.AddDate(0, 0, 1)):
		return at.Format("01-02 15:04")
	case !at.Before(today):
		return tx("今天 ") + clock
	case at.After(today.AddDate(0, 0, -1)):
		return tx("昨天 ") + clock
	}
	return at.Format("01-02") + " " + clock
}
