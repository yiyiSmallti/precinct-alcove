package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// A bot's conversation besides its messages: the reply it is writing, as
// it streams in (App.OnBotDraft), and the composer's pick of the model it
// runs on (App.SetBotModel).

// onBotDraft keeps the window's copy of a reply being written (any
// goroutine).
func (s *Shell) onBotDraft(bot string, d *app.BotDraft) {
	s.post(func() {
		if s.bots.live == nil {
			s.bots.live = map[string]*app.BotDraft{}
		}
		if d == nil {
			delete(s.bots.live, bot)
			return
		}
		s.bots.live[bot] = d
	})
}

// liveDraft is the reply a contact whose home is here is writing, if any.
func (s *Shell) liveDraft(ct app.Contact) *app.BotDraft {
	if s.App == nil || ct.Home != s.App.Identity.ID {
		return nil
	}
	return s.bots.live[ct.ID]
}

// draftReply is a bot's reply as it is being written: the text so far, and
// that it is still writing.
func (s *Shell) draftReply(c *ui.Context, pal *palette, ct app.Contact, d *app.BotDraft) {
	ui.Column(c).Key("live").Gap(4).Children(func() {
		if d.Text != "" {
			markdown.View(c, d.Text, pal.md)
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, fmt.Sprintf(tx("%s 正在输入…"), ct.Name)).FontSize(12).TextColor(pal.subtle)
		})
	})
}

// picksModel reports whether the owner picks a contact's model here: a bot
// of their own whose home is this device, as its brain runs here on this
// device's credentials. The organisation's run on its route.
func (s *Shell) picksModel(ct app.Contact) bool {
	return s.App != nil && !s.isRemote() && ct.Home == s.App.Identity.ID &&
		ct.Source != bots.SourceOrg && !strings.HasPrefix(ct.ID, "org:") && len(s.creds) > 0
}

// botModelChip is the composer's model for a bot: its own pick, or the
// default the way Index runs. It shares the chip look and panel with tasks,
// with 跟随默认 on top and no context (a bot's turns are not counted here).
func (s *Shell) botModelChip(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, fit composerFit) {
	picked, activeCred, m, curModel := s.botActiveModel(ct, ch)
	def := s.defaultModelName()
	tip := fmt.Sprintf(tx("%s 用的模型：%s"), ct.Name, modelTitle(m))
	if len(m.Efforts) > 0 {
		tip += " · " + effortName(s.runEffort(activeCred.ID, m))
	}
	if picked {
		tip += tx("（只对它生效）")
	} else {
		tip += tx("（跟随默认）")
	}
	chip := composerChip(c, pal, "bot-model", tx("模型"), ch.modelChip).Tooltip(tip).Shrink(1)
	chip.Children(func() {
		s.modelChipBody(c, pal, activeCred, m, fit, ch.picking)
	})
	if chip.Clicked() {
		ch.modelChip = !ch.modelChip
		ch.modelRail = false
	}
	ui.PopoverBase(c, chip, &ch.modelChip, func(panel ui.Element) {
		floatSurface(c, pal, panel.AttachTo(chip, ui.AnchorBottomLeft, ui.AnchorTopLeft).Margin(4, 0, 0, 0).Width(312).Padding(4))
		s.botModelPanel(c, pal, ct, ch, activeCred, curModel, !picked, def)
	})
}

// botActiveModel resolves the effective credential and catalog.Model a bot
// runs on, whether pinned to its own pick or following the default.
func (s *Shell) botActiveModel(ct app.Contact, ch *botChat) (picked bool, activeCred credentials.Credential, m catalog.Model, curModel string) {
	_, picked, cur, curModel := s.botModel(ct, ch)
	if picked && cur.ID != "" {
		activeCred = cur
		activeCred.Model = curModel
	} else if def := s.defaultCred(); def != nil {
		activeCred = *def
	}
	if activeCred.ID != "" && s.App != nil {
		m, _ = s.runModel(activeCred)
	}
	if m.ID == "" {
		m = catalog.Model{ID: curModel}
	}
	return picked, activeCred, m, curModel
}

// botModel is the model a bot runs on: its own pick and that service (nil when
// it follows the default, or when the service it was set to is gone), and the
// model it runs on now.
func (s *Shell) botModel(ct app.Contact, ch *botChat) (app.BotModel, bool, credentials.Credential, string) {
	pick, picked := s.settings.Bots.Models[ct.ID]
	var cur credentials.Credential
	if picked {
		i := slices.IndexFunc(s.creds, func(cr credentials.Credential) bool { return cr.ID == pick.Credential })
		if i < 0 {
			picked = false // its service is gone: it runs on the default
		} else {
			cur = s.creds[i]
		}
	}
	if !picked {
		return pick, false, credentials.Credential{}, s.defaultModelName()
	}
	model := pick.Model
	if model == "" || !slices.Contains(app.BotModelChoices(cur), model) {
		model = credentials.ModelOf(cur)
	}
	return pick, true, cur, model
}

// defaultModelName is the default model on this device, "" when there is none.
func (s *Shell) defaultModelName() string {
	if def := s.defaultCred(); def != nil {
		return credentials.ModelOf(*def)
	}
	return ""
}

// botModelPanel is the model panel a bot's chip and its settings row open:
// one state, one panel.
func (s *Shell) botModelPanel(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, _ credentials.Credential, _ string, follow bool, defModel string) {
	_, activeCred, m, _ := s.botActiveModel(ct, ch)
	s.modelPanel(c, pal, modelMenu{
		cur: activeCred, model: m, bot: true, follow: follow, defModel: defModel,
		pick:    func(id, model string) { s.setBotModel(ct, ch, &app.BotModel{Credential: id, Model: model}) },
		follow_: func() { s.setBotModel(ct, ch, nil) },
		setup: func() {
			ch.modelChip, ch.modelRail = false, false
			s.page, s.prefs.tab = PageSettings, tabModel
		},
	})
}

// setBotModel saves a bot's model pick; nil goes back to the default.
func (s *Shell) setBotModel(ct app.Contact, ch *botChat, m *app.BotModel) {
	if ch.picking {
		return
	}
	ch.picking, ch.err = true, ""
	go func() {
		err := s.App.SetBotModel(ct.ID, m)
		s.reload()
		s.post(func() {
			ch.picking = false
			if err != nil {
				ch.err = tx("没换成模型：") + err.Error()
			}
		})
	}()
}
