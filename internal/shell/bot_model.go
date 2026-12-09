package shell

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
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
	ui.Column(c).Key("live").Gap(6).Children(func() {
		if d.Text != "" {
			markdown.View(c, d.Text, pal.md)
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, ct.Name+" 正在输入…").FontSize(12).TextColor(pal.subtle)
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
// default the way Index runs; a click lists the enabled models of every
// service.
func (s *Shell) botModelChip(c *ui.Context, pal *palette, ct app.Contact, ch *botChat) {
	pick, picked := s.settings.Bots.Models[ct.ID]
	defModel := ""
	if def := s.defaultCred(); def != nil {
		defModel = credentials.ModelOf(*def)
	}
	var cur credentials.Credential
	if picked {
		i := slices.IndexFunc(s.creds, func(cr credentials.Credential) bool { return cr.ID == pick.Credential })
		if i < 0 {
			picked = false // its service is gone: it runs on the default
		} else {
			cur = s.creds[i]
		}
	}
	label, curModel := "默认 · "+defModel, ""
	if picked {
		curModel = pick.Model
		if curModel == "" || cur.Provider == credentials.Custom || !slices.Contains(credentials.EnabledModels(cur), curModel) {
			curModel = credentials.ModelOf(cur)
		}
		label = curModel
	}
	chip := ui.Row(c).Key("bot-model").Height(26).Padding(0, 7, 0, 10).Gap(4).AlignItems(ui.Center).Radius(13).
		Cursor(ui.CursorPointer).Focusable().Label("模型").Tooltip(ct.Name + " 用的模型，只对它生效").Shrink(1).MinWidth(0).Transition(fade)
	if chip.Hovered() {
		chip.Background(pal.hover)
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(0)
		if ch.picking {
			ui.Spinner(c).Size(11, 11)
		} else {
			ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
		}
	})
	chip.PopoverMenuButton(func(mn *ui.Menu) {
		if mn.Item("跟随默认（"+defModel+"）").Radio(!picked).Chosen() && picked {
			s.setBotModel(ct, ch, nil)
		}
		mn.Separator()
		for _, cr := range s.creds {
			for _, model := range credentials.EnabledModels(cr) {
				name := model
				if len(s.creds) > 1 {
					name += " · " + cr.Label
				}
				on := picked && cr.ID == cur.ID && model == curModel
				if mn.Item(name).Radio(on).Chosen() && !on {
					s.setBotModel(ct, ch, &app.BotModel{Credential: cr.ID, Model: model})
				}
			}
		}
		mn.Separator()
		if mn.Item("模型设置…").Chosen() {
			s.page, s.prefs.tab = PageSettings, tabModel
		}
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
				ch.err = "没换成模型：" + err.Error()
			}
		})
	}()
}
