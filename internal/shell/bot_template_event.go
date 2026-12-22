package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// botEventDraft is the event automation a template's bot is created with.
type botEventDraft struct {
	on           bool
	place, token string
}

// templateEvent offers the template's event automation on the create page.
func (s *Shell) templateEvent(c *ui.Context, pal *palette, d *botDialog) {
	e, ok := d.template.EventRule()
	if !ok || d.draft.Imported {
		return
	}
	if botToggle(c, pal, "event", fmt.Sprintf(tx("按事件运行 · %s"), tx(e.When)), d.event.on) {
		d.event.on = !d.event.on
	}
	botHint(c, fmt.Sprintf(tx("有事件时自动派发「%s」，每次会用一次模型额度。默认不开启，之后可在自动化页修改。"), tx(e.Task)))
	if !d.event.on {
		return
	}
	linear := strings.HasPrefix(e.Event, "linear.")
	label, hint := tx("GitHub 仓库"), "owner/repo"
	if linear {
		label, hint = tx("Linear 团队"), tx("团队代号，如 ENG")
		if e.Event == "linear.mentioned" {
			hint = tx("团队代号，留空为全部团队")
		}
	}
	textField(c, pal, &d.event.place, btnM, true).Label(label).Placeholder(hint)
	if linear {
		textField(c, pal, &d.event.token, btnM, true).Label(tx("Linear 令牌")).Placeholder(tx("Linear 个人 API 令牌，保存在系统钥匙串")).Password()
	}
	botHint(c, autoCheckHint())
}

// templateAutomation is the automation the create page asks for.
func templateAutomation(d *botDialog) (app.AutomationInput, bool) {
	e, ok := d.template.EventRule()
	if !ok || !d.event.on || d.draft.Imported {
		return app.AutomationInput{}, false
	}
	return app.AutomationInput{
		Name: e.Task, Prompt: e.Prompt, TZ: "Local", Token: strings.TrimSpace(d.event.token),
		Options: app.AutomationOptions{Event: e.Event, Place: d.event.place},
	}, true
}

// createFromDraft makes the bot, and its event automation when one is asked
// for. The automation is checked first, so a mistyped repository makes
// neither; a failure after that leaves the bot and says so on the automations
// page, with the form filled in.
func (s *Shell) createFromDraft(d *botDialog) {
	draft := d.draft
	in, event := templateAutomation(d)
	s.botOperation(d, func() (func(), error) {
		if event {
			if err := app.CheckEventInput(in); err != nil {
				return nil, err
			}
		}
		b, err := s.App.NewContact(draft)
		if err != nil {
			return nil, err
		}
		var failed error
		if event {
			in.Bot = b.ID
			_, failed = s.App.SaveAutomation(in)
		}
		return func() {
			s.bots.dialog = nil
			s.page = botPage(b.Home, b.ID)
			s.loadContacts()
			s.autos.read = time.Time{}
			if failed != nil {
				s.openAutomationsPage()
				s.autos.editing = eventForm(in, describe(failed))
			}
		}, nil
	})
}

// eventForm is the automation form filled in from in.
func eventForm(in app.AutomationInput, err string) *autoForm {
	f := &autoForm{autoEditor: newAutoEditor(), bot: in.Bot, prompt: in.Prompt, at: "09:00", day: 1, err: err}
	f.mode, f.name, f.token = "event", in.Name, in.Token
	f.opts.Event, f.opts.Place = in.Options.Event, in.Options.Place
	return f
}

// eventTemplates are the templates whose event the automation form's own
// menu offers too.
func eventTemplates() []bots.TemplateEvent {
	var out []bots.TemplateEvent
	for _, t := range bots.Templates {
		if e, ok := t.EventRule(); ok {
			out = append(out, e)
		}
	}
	return out
}
