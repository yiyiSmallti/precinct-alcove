package shell

// The 自动化 page: every bot's schedule triggers in one list, the ones that
// failed on top, then the ones turned on, then the paused ones folded away.
// Each row is a switch, the trigger's name, when it runs in words, the bot
// it is given to, the last seven runs as bars and when it last ran; the form
// under 新建 hands one to a bot, and 先试跑一次 runs it now.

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
	// err is why the last save or trial did not go through.
	err string
}

// autoForm is the new-automation form, or one being edited.
type autoForm struct {
	id     string // "" while it is a new one
	bot    string
	prompt string
	ws     string
	weekly bool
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
		contacts := s.App.Contacts()
		s.post(func() {
			s.autos.list, s.autos.contacts, s.autos.read = list, contacts, time.Now()
			s.autos.loading = false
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
	s.autos.err = ""
	s.autos.editing = &autoForm{bot: bot, ws: ws, at: "09:00", day: 1}
}

// editAutomation opens the form on an automation the list shows.
func (s *Shell) editAutomation(at app.Automation) {
	s.autos.err = ""
	f := &autoForm{id: at.ID, bot: at.Bot, prompt: at.Prompt, ws: at.Workspace, at: "09:00", paused: at.Paused}
	if at.Prompt == "" {
		f.prompt = at.Name
	}
	if day, clock, ok := scheduleOf(at.Cron); ok {
		f.day, f.at = day, clock
		f.weekly = day >= 0
	}
	s.autos.editing = f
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
	enabled, _ := s.automationCounts()
	topBar(c, pal, func() {
		ui.Icon(c, icClock).Size(15, 15).TextColor(t.TextMuted)
		ui.Text(c, "自动化").FontSize(14).Bold().Grow(1)
		ui.Text(c, fmt.Sprintf("%d 个启用", enabled)).FontSize(12).TextColor(t.TextMuted)
		if button(c, btnPrimary, "新建").Clicked() {
			s.newAutomation("")
		}
	})
	shown := s.shownAutomations()
	pageColumn(c, pal, "", "", func() {
		if s.autos.err != "" {
			ui.Text(c, s.autos.err).FontSize(12).TextColor(t.Danger).Padding(0, 0, 4).Selectable()
		}
		if s.autos.editing != nil {
			s.automationForm(c, pal)
		}
		if len(s.autos.list) > 0 {
			s.automationFilters(c, pal)
		}
		failed := s.automationFailures(shown)
		if len(failed) > 0 {
			s.automationSection(c, pal, "需要关注", len(failed), false)
			cardBox(c, pal, cardPlain).Clip().Children(func() {
				ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
					for i, at := range failed {
						s.automationFailedRow(c, pal, at, i == len(failed)-1)
					}
				})
			})
		}
		var on []app.Automation
		var off []app.Automation
		for _, at := range shown {
			if at.Paused {
				off = append(off, at)
			} else {
				on = append(on, at)
			}
		}
		if len(on) > 0 {
			s.automationSection(c, pal, "启用中", len(on), false)
			cardBox(c, pal, cardPlain).Clip().Children(func() {
				ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
					for i, at := range on {
						s.automationRow(c, pal, at, i == len(on)-1)
					}
				})
			})
		}
		if len(off) > 0 {
			s.automationSection(c, pal, "已暂停", len(off), true)
			if s.autos.pausedOpen {
				cardBox(c, pal, cardPlain).Clip().Children(func() {
					ui.Column(c).Margin(0, 0, 0, 0).Children(func() {
						for i, at := range off {
							s.automationRow(c, pal, at, i == len(off)-1)
						}
					})
				})
			}
		}
		if len(s.autos.list) == 0 && s.autos.editing == nil {
			if s.autos.loading {
				ui.Text(c, "正在读这台设备上的自动化…").FontSize(13).TextColor(t.TextMuted).Padding(20, 2)
				return
			}
			ui.Column(c).Children(func() {
				emptyState(c, icClock, t.Accent, "还没有自动化", "自动化是一个 bot 的定时任务：到点了它就开一个自己的任务，用它的技能和凭据去做。", func() {
					if button(c, btnPrimary, "新建自动化").Clicked() {
						s.newAutomation("")
					}
				})
			})
			return
		}
		if len(shown) == 0 && s.autos.editing == nil {
			ui.Text(c, "这个 bot 还没有自动化。").FontSize(13).TextColor(t.TextMuted).Padding(12, 2)
		}
	})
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

// automationSection opens a group of the page: its title, its count, and for
// a folded group a chevron that opens it.
func (s *Shell) automationSection(c *ui.Context, pal *palette, title string, n int, fold bool) {
	t := c.Theme()
	e := ui.Row(c).Height(30).Gap(8).AlignItems(ui.Center).Padding(4, 2, 0)
	if fold {
		e.Cursor(ui.CursorPointer).Focusable().Label(title).Radius(radM).Transition(fade)
		if e.Hovered() {
			e.Background(pal.hover)
		}
	}
	e.Children(func() {
		if fold {
			rot := float32(0)
			if s.autos.pausedOpen {
				rot = 180
			}
			ui.Icon(c, icChevron).Size(13, 13).TextColor(t.TextMuted).Rotate(rot)
		}
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(inkOr(t, fold && !s.autos.pausedOpen))
		countTag(c, pal.subtle, n)
	})
	if fold && e.Clicked() {
		s.autos.pausedOpen = !s.autos.pausedOpen
	}
}

// automationFilters are the bots' pictures, one per bot that has an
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
	t := c.Theme()
	ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		all := chipButton(c, pal, "af:", "筛选 全部", s.autos.filter == "")
		all.Children(func() { ui.Text(c, "全部").FontSize(12) })
		if all.Clicked() {
			s.autos.filter = ""
		}
		for _, w := range list {
			on := s.autos.filter == w.id
			b := chipButton(c, pal, "af:"+w.id, "筛选 "+w.name, on)
			b.Children(func() {
				if ct, ok := s.automationContact(w.id); ok {
					avatar(c, s.botAvatar(ct), 14)
				}
				ui.Text(c, w.name).FontSize(12).TextColor(inkOr(t, !on))
			})
			if b.Clicked() {
				if on {
					s.autos.filter = ""
				} else {
					s.autos.filter = w.id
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
		return "暂停 " + name
	}
	return "启用 " + name
}

// automationRow is one automation turned on.
func (s *Shell) automationRow(c *ui.Context, pal *palette, at app.Automation, last bool) {
	t := c.Theme()
	// The switch is the automation being on, which is its schedule not being
	// paused: bound to Paused itself, an automation that runs drew as off.
	on := !at.Paused
	ui.Row(c).Key("auto:"+at.ID).Height(44).Padding(0, 12).Gap(8).AlignItems(ui.Center).Transition(fade).
		BorderWidth(0, 0, boolInt(last), 0).BorderColor(pal.hairline).Children(func() {
		if toggle(c, &on).Label(autoSwitchLabel(at.Name, on)).Changed() {
			s.setAutomationPaused(at, !on)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, at.Name).FontSize(13).FontWeight(600).SingleLine().MinWidth(0).Shrink(1)
				ui.Text(c, autoWords(at.Cron, at.TZ)).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0)
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if ct, ok := s.automationContact(at.Bot); ok {
					avatar(c, s.botAvatar(ct), 12)
				}
				ui.Text(c, at.BotName).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				if at.WorkspaceName != "" {
					ui.Text(c, "· "+at.WorkspaceName).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				}
			})
		})
		runBars(c, pal, at.Runs)
		ui.Text(c, autoWhen(at.Last, at.Next, at.Paused)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
		if smallButton(c, btnGhost, "改").Tooltip("编辑 " + at.Name).Clicked() {
			s.editAutomation(at)
		}
	})
}

// automationFailedRow is an automation whose last run failed: what it was,
// why it stopped, and the way to fix it.
func (s *Shell) automationFailedRow(c *ui.Context, pal *palette, at app.Automation, last bool) {
	t := c.Theme()
	f := at.Failed
	ui.Row(c).Key("auto-fail:"+at.ID).Padding(8, 12).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, boolInt(last), 0).BorderColor(pal.hairline).Children(func() {
		if ct, ok := s.automationContact(at.Bot); ok {
			avatar(c, s.botAvatar(ct), 22)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, at.Name).FontSize(13).FontWeight(600).SingleLine().MinWidth(0).Shrink(1)
				markTag(c, pal, t.Danger, "没跑成")
				ui.Text(c, autoWords(at.Cron, at.TZ)+" · "+at.BotName).FontSize(11.5).TextColor(pal.subtle).SingleLine()
				ui.Text(c, autoWhen(f.At, time.Time{}, true)).FontSize(11.5).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			})
			if f.Remark != "" {
				ui.Text(c, f.Remark).FontSize(12).TextColor(t.TextMuted).MaxLines(2).LineHeight(1.45)
			}
		})
		if smallButton(c, btnSecondary, "去修复").Clicked() {
			s.openBotPage(at.BotHome, at.Bot)
		}
		if smallButton(c, btnGhost, "已读").Tooltip("把这次失败放到一边").Clicked() {
			if s.autos.aside == nil {
				s.autos.aside = map[string]bool{}
			}
			s.autos.aside[at.Bot+"/"+at.ID] = true
		}
	})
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
		s.notice = "不知道这个 bot 在哪台设备上，打不开它的页面"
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
				s.autos.err = "没能改这条：" + describe(err)
			} else {
				s.autos.err = ""
			}
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}

// automationForm is the new-automation form: 交给, 做什么, 什么时候, 在哪,
// and the two ways out, 先试跑一次 and 保存.
func (s *Shell) automationForm(c *ui.Context, pal *palette) {
	t := c.Theme()
	f := s.autos.editing
	title := "新自动化"
	if f.id != "" {
		title = "改自动化"
	}
	cardBox(c, pal, cardPlain).Children(func() {
		ui.Row(c).Height(40).Padding(0, 8, 0, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).Grow(1)
			if smallButton(c, btnGhost, "关闭").Tooltip("关闭表单").Clicked() {
				s.autos.editing = nil
			}
		})
		ui.Column(c).Padding(12, 12, 12).Gap(12).Children(func() {
			// 交给
			s.formRow(c, pal, "交给", func() {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, ct := range s.autos.contacts {
						on := f.bot == ct.ID
						b := chipButton(c, pal, "ab:"+ct.ID, "交给 "+ct.Name, on)
						b.Children(func() {
							avatar(c, s.botAvatar(ct), 14)
							ui.Text(c, ct.Name).FontSize(12).TextColor(inkOr(t, !on))
						})
						if b.Clicked() {
							f.bot = ct.ID
						}
					}
				})
			})
			// 做什么
			s.formRow(c, pal, "做什么", func() {
				areaField(c, pal, &f.prompt, btnM, true).Lines(3, 8)
			})
			// 什么时候
			s.formRow(c, pal, "什么时候", func() {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, k := range []struct {
						weekly bool
						label  string
					}{{false, "每天"}, {true, "每周"}} {
						on := f.weekly == k.weekly
						b := chipButton(c, pal, fmt.Sprint("ak:", k.label), "什么时候 "+k.label, on)
						b.Children(func() { ui.Text(c, k.label).FontSize(12).TextColor(inkOr(t, !on)) })
						if b.Clicked() {
							f.weekly = k.weekly
						}
					}
					if f.weekly {
						for i := 1; i <= 6; i++ {
							day := i
							on := f.day == day
							b := chipButton(c, pal, fmt.Sprint("ad:", day), autoWeekdays[day], on)
							b.Children(func() { ui.Text(c, autoWeekdays[day]).FontSize(12).TextColor(inkOr(t, !on)) })
							if b.Clicked() {
								f.day = day
							}
						}
						on := f.day == 0
						b := chipButton(c, pal, "ad:0", autoWeekdays[0], on)
						b.Children(func() { ui.Text(c, autoWeekdays[0]).FontSize(12).TextColor(inkOr(t, !on)) })
						if b.Clicked() {
							f.day = 0
						}
					}
					ui.Box(c).Width(4)
					textField(c, pal, &f.at, btnS, true).Width(72)
					ui.Text(c, time.Local.String()).FontSize(11.5).TextColor(pal.subtle)
				})
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Padding(4, 0, 0).Children(func() {
					for _, k := range []string{"推 tag 时", "收到消息时"} {
						disabled := ui.Row(c).Height(btnS.h).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).
							Border(1, pal.hairline).Children(func() {
							ui.Text(c, k).FontSize(12).TextColor(pal.subtle)
						})
						disabled.Tooltip("触发器还不支持这种时机，先做时间类")
					}
					ui.Text(c, "这两种时机触发器还不支持，先做时间类。").FontSize(11.5).TextColor(pal.subtle).SingleLine()
				})
			})
			// 在哪
			s.formRow(c, pal, "在哪", func() {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, w := range s.workspaces {
						w := w
						on := f.ws == w.ID
						b := chipButton(c, pal, "aw:"+w.ID, "在哪 "+s.wsName(w), on)
						b.Children(func() { ui.Text(c, s.wsName(w)).FontSize(12).TextColor(inkOr(t, !on)) })
						if b.Clicked() {
							f.ws = w.ID
						}
					}
					on := f.ws == ""
					b := chipButton(c, pal, "aw:", "在哪 由 bot 选", on)
					b.Children(func() { ui.Text(c, "由 bot 选设备").FontSize(12).TextColor(inkOr(t, !on)) })
					if b.Clicked() {
						f.ws = ""
					}
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnSecondary, "先试跑一次", !f.busy).Clicked() {
					s.tryAutomation(f)
				}
				ui.Text(c, "立刻让这个 bot 跑一次，看看它做出来的样子。").FontSize(11.5).TextColor(pal.subtle).Grow(1)
				if usableButton(c, btnPrimary, "保存", !f.busy).Clicked() {
					s.saveAutomation(f)
				}
			})
		})
	})
}

// formRow is one row of the form: its name at the left, its control at the
// right.
func (s *Shell) formRow(c *ui.Context, pal *palette, label string, body func()) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Width(56).Shrink(0).Padding(4, 0, 0).Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(body)
	})
}

// automationInput is the form as the app takes it: the clock becomes a
// schedule, and the time is the device's own.
func (s *Shell) automationInput(f *autoForm) (app.AutomationInput, error) {
	clock := strings.TrimSpace(f.at)
	h, m, err := parseClock(clock)
	if err != nil {
		return app.AutomationInput{}, fmt.Errorf("几点跑写成 09:00 这样")
	}
	cron := fmt.Sprintf("%d %d * * *", m, h)
	if f.weekly {
		cron = fmt.Sprintf("%d %d * * %d", m, h, f.day)
	}
	return app.AutomationInput{ID: f.id, Bot: f.bot, Prompt: f.prompt, Workspace: f.ws,
		Cron: cron, TZ: time.Local.String(), Paused: f.paused}, nil
}

// saveAutomation writes the form's automation to its bot.
func (s *Shell) saveAutomation(f *autoForm) {
	in, err := s.automationInput(f)
	if err != nil {
		f.err = err.Error()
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
			s.autos.editing = nil
			s.autos.err = ""
			s.autos.read = time.Time{}
			s.loadAutomations()
		})
	}()
}

// tryAutomation runs the form's automation once now, without saving it.
func (s *Shell) tryAutomation(f *autoForm) {
	in, err := s.automationInput(f)
	if err != nil {
		f.err = err.Error()
		return
	}
	f.busy, f.err = true, ""
	go func() {
		card, err := s.App.TryAutomation(context.Background(), in)
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				return
			}
			f.err = ""
			s.autos.err = "已经交给 " + s.automationBotName(card.Assignee) + " 试跑一次，任务在「看板」里。"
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
		return "每天 " + clock + autoZone(tz)
	}
	return autoWeekdays[day] + " " + clock + autoZone(tz)
}

// autoZone names the time zone of a rule that is not the device's own.
func autoZone(tz string) string {
	if tz == "" || tz == time.Local.String() {
		return ""
	}
	return "（" + tz + "）"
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
			return "已暂停"
		}
		return "还没跑过"
	}
	at = at.Local()
	now := time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	clock := at.Format("15:04")
	switch {
	case at.After(today):
		return "今天 " + clock
	case at.After(today.AddDate(0, 0, -1)):
		return "昨天 " + clock
	}
	return at.Format("01-02") + " " + clock
}

// boolInt is 1 for true, 0 for false: a border's width.
func boolInt(b bool) float32 {
	if b {
		return 0
	}
	return 1
}
