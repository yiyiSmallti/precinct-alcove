package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/issues"
)

// pickOption is one choice of an issuePicker.
type pickOption struct {
	id, text string
	sub      string // what tells two of the same text apart
	on       bool
}

// pickShown is as many choices as a picker lists at once; typing finds the rest.
const pickShown = 60

// issuePicker is a chip that opens a list to choose from, which typing narrows.
// With free, what is typed can be taken as it is, for a choice the service did
// not list.
func (s *Shell) issuePicker(c *ui.Context, pal *palette, key, label, text string, on, usable bool, options []pickOption, free string, pick func(id string)) {
	s.issuePickFrom(c, pal, pickerFace(c, pal, chipButton(c, pal, "pick:"+key, label, on), text, usable), key, usable, options, free, pick)
}

// issueCellPicker is issuePicker in a cell of a table: no edge, so a table of
// them reads as words.
func (s *Shell) issueCellPicker(c *ui.Context, pal *palette, key, label, text string, usable bool, options []pickOption, pick func(id string)) {
	s.issuePickFrom(c, pal, pickerFace(c, pal, footChip(c, pal, "pick:"+key, label, false), text, usable), key, usable, options, "", pick)
}

// issueFilterPick is issuePicker among the pills that narrow a list.
func (s *Shell) issueFilterPick(c *ui.Context, pal *palette, key, label, text string, on bool, options []pickOption, free string, pick func(id string)) {
	s.issuePickFrom(c, pal, pillMenuLook(c, pal, "pick:"+key, label, text, on), key, true, options, free, pick)
}

func pickerFace(c *ui.Context, pal *palette, chip ui.Element, text string, usable bool) ui.Element {
	chip.Children(func() {
		ink := c.Theme().Text
		if !usable {
			ink = pal.subtle
		}
		ui.Text(c, text).FontSize(12).TextColor(ink).SingleLine().Ellipsis("…").MaxWidth(220).Shrink(1).MinWidth(0)
		ui.Icon(c, icChevron).Size(11, 11).TextColor(pal.subtle).Shrink(0)
	})
	return chip
}

// issuePickFrom opens the list of options under chip.
func (s *Shell) issuePickFrom(c *ui.Context, pal *palette, chip ui.Element, key string, usable bool, options []pickOption, free string, pick func(id string)) {
	u := &s.issues
	t := c.Theme()
	if chip.Clicked() && usable {
		if u.pick == key {
			u.pick = ""
		} else {
			u.pick, u.pickQuery = key, ""
		}
	}
	if u.pick != key {
		return
	}
	open := true
	choose := func(id string) {
		open = false
		pick(id)
	}
	ui.PopoverBase(c, chip, &open, func(panel ui.Element) {
		floatSurface(c, pal, panel.Margin(4, 0, 0, 0).Width(280).Padding(8))
		ui.Column(c).Gap(4).Children(func() {
			q := strings.TrimSpace(u.pickQuery)
			in := textField(c, pal, &u.pickQuery, btnM, true).Placeholder(tx("输入来查找")).AutoFocus()
			var shown []pickOption
			for _, o := range options {
				if q == "" || strings.Contains(strings.ToLower(o.text+" "+o.sub), strings.ToLower(q)) {
					shown = append(shown, o)
				}
			}
			more := max(0, len(shown)-pickShown)
			shown = shown[:len(shown)-more]
			if in.Submitted() && q != "" {
				if len(shown) == 1 {
					choose(shown[0].id)
				} else if free != "" {
					choose(q)
				}
			}
			ui.Scroll(c).MaxHeight(280).Children(func() {
				ui.Column(c).Children(func() {
					for _, o := range shown {
						if listRow(c, pal, "opt:"+o.id, o.text, o.on, func() {
							ui.Text(c, o.text).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if o.sub != "" {
								ui.Text(c, o.sub).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").MaxWidth(110)
							}
							if o.on {
								ui.Icon(c, icCheck).Size(12, 12).TextColor(t.Accent).Shrink(0)
							}
						}) {
							choose(o.id)
						}
					}
					if free != "" && q != "" {
						if listRow(c, pal, "free", free+"「"+q+"」", false, func() {
							ui.Text(c, free+"「"+q+"」").FontSize(12.5).TextColor(pal.link).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}) {
							choose(q)
						}
					}
				})
			})
			switch {
			case more > 0:
				ui.Text(c, fmt.Sprintf(tx("还有 %d 个，输入关键词查找"), more)).FontSize(11.5).TextColor(pal.subtle)
			case len(options) == 0:
				ui.Text(c, tx("没有可选的")).FontSize(11.5).TextColor(pal.subtle)
			case len(shown) == 0 && free == "":
				ui.Text(c, tx("没有匹配的")).FontSize(11.5).TextColor(pal.subtle)
			}
		})
	})
	if !open && u.pick == key {
		u.pick, u.pickQuery = "", ""
	}
}

func userOptions(users []issues.User, on func(issues.User) bool) []pickOption {
	out := make([]pickOption, 0, len(users))
	for _, u := range users {
		o := pickOption{id: u.Handle(), text: u.Display(), on: on(u)}
		if !strings.EqualFold(u.Login, o.text) {
			o.sub = u.Login
		}
		if o.sub == "" {
			o.sub = u.Email
		}
		out = append(out, o)
	}
	return out
}

func labelOptions(labels []issues.Label, on func(string) bool) []pickOption {
	out := make([]pickOption, 0, len(labels))
	for _, l := range labels {
		out = append(out, pickOption{id: l.Name, text: l.Name, on: on(l.Name)})
	}
	return out
}
