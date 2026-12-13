package shell

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Flow pages (settings_page v1.1): a page that leads with a hero, shows a
// board of lanes, timelines, lists and diffs, and splits the rest into a
// main column and an aside. Sections are laid out in their order; the
// first main or aside section places both columns.

var flowDisplays = map[string]bool{"hero": true, "lanes": true, "timeline": true, "list": true, "diff": true}

// menuSections are a flow page's sections placed "menu": what the page can
// do to the item but is not its main business (改派, 关闭). They open from the
// page header's ⋯ instead of taking a card of the page.
func menuSections(p settingsPage) []settingsSection {
	var out []settingsSection
	for _, sec := range p.Sections {
		if sec.Place == "menu" {
			out = append(out, sec)
		}
	}
	return out
}

// pageHeroTitle is the title of the page's hero, when it has one: the item
// the page is about (an issue, a project), shown as the last crumb of the
// page's breadcrumb.
func pageHeroTitle(p settingsPage) string {
	for _, sec := range p.Sections {
		if sec.Display == "hero" {
			return sec.Title
		}
	}
	return ""
}

// flow reports whether the page uses any of v1.1; older pages keep the
// settings box.
func (p settingsPage) flow() bool {
	if p.Layout == "wide" {
		return true
	}
	for _, sec := range p.Sections {
		if flowDisplays[sec.Display] || sec.Place != "" {
			return true
		}
	}
	return false
}

// toneColor is a tone's color: the task states' colors, the theme's
// danger and accent, and the faint gray of anything else.
func toneColor(c *ui.Context, pal *palette, tone string) ui.Color {
	return toneColorOf(c.Theme(), pal, tone)
}

// toneColorOf is toneColor without a build, for the checks the tests make.
func toneColorOf(th *ui.Theme, pal *palette, tone string) ui.Color {
	switch tone {
	case "running":
		return pal.running
	case "waiting":
		return pal.waiting
	case "done":
		return pal.done
	case "danger":
		return th.Danger
	case "accent":
		return th.Accent
	}
	return pal.subtle
}

// chips draws each chip as a word on a capsule tinted in its tone; an
// untoned chip is a quiet tag.
func chips(c *ui.Context, pal *palette, list []chip) {
	for _, ch := range list {
		if ch.Label == "" {
			continue
		}
		if ch.Tone == "" {
			tag(c, pal, ch.Label)
			continue
		}
		toneTag(c, pal, ch.Tone, ch.Label)
	}
}

// person is a name's first letter on a round of 笺: people are round,
// workspaces square.
func person(c *ui.Context, pal *palette, name string, size float32) {
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(name))
	if r == utf8.RuneError {
		r = '?'
	}
	ui.Column(c).Size(size, size).Radius(size / 2).Background(pal.avatar).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, strings.ToUpper(string(r))).FontSize(size * 0.5).FontWeight(600).TextColor(c.Theme().TextMuted)
	})
}

func (s *Shell) flowPageView(c *ui.Context, pal *palette, plugin string, ct sidecar.Contribution, f *settingsForm, narrow bool, title string) {
	t := c.Theme()
	secs := f.page.Sections
	var main, aside []int
	for i, sec := range secs {
		switch sec.Place {
		case "main":
			main = append(main, i)
		case "aside":
			aside = append(aside, i)
		case "menu":
			// The page header's ⋯ holds these (see pluginPageView).
		}
	}
	// The aside is too narrow for labels beside their controls.
	column := func(list []int, narrow bool) {
		for _, i := range list {
			s.flowSection(c, pal, plugin, ct.ID, f, secs[i], i, narrow)
		}
	}
	placed := false
	ui.Column(c).Key(ct.ID).Gap(20).Children(func() {
		if title != "" {
			display(c, pal, title, 22)
		}
		if f.err != "" {
			ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Radius(radL).Background(t.Danger.Alpha(0.08)).Border(1, t.Danger.Alpha(0.16)).Children(func() {
				ui.Icon(c, icAlert).Size(15, 15).TextColor(t.Danger)
				ui.Text(c, f.err).FontSize(13).TextColor(t.Danger).Grow(1).MinWidth(0).Selectable()
			})
		}
		for i, sec := range secs {
			if sec.Place == "menu" {
				continue
			}
			if sec.Place != "main" && sec.Place != "aside" {
				s.flowSection(c, pal, plugin, ct.ID, f, sec, i, narrow)
				continue
			}
			if placed {
				continue
			}
			placed = true
			if narrow || len(main) == 0 || len(aside) == 0 {
				ui.Column(c).Key("columns").Gap(16).Children(func() { column(append(append([]int{}, main...), aside...), narrow) })
				continue
			}
			ui.Row(c).Key("columns").Gap(20).Wrap().AlignItems(ui.Start).Children(func() {
				ui.Column(c).Grow(2).Basis(460).MinWidth(0).Gap(16).Children(func() { column(main, false) })
				ui.Column(c).Grow(1).Basis(300).MinWidth(0).Gap(16).Children(func() { column(aside, true) })
			})
		}
		// A page with inputs keeps its 保存 unless it says submit: false, as the settings box does.
		if f.page.Submit != nil && !*f.page.Submit {
			return
		}
		for _, sec := range secs {
			for _, fd := range sec.Fields {
				if fd.Type == "button" {
					continue
				}
				ui.Row(c).Key("save").Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					if f.status != "" && !f.dirty {
						ui.Text(c, f.status).FontSize(12.5).TextColor(t.TextMuted)
					}
					if f.busy {
						ui.Spinner(c)
					}
					if usableButton(c, btnPrimary, "保存", !f.busy).Clicked() {
						s.submit(plugin, ct.ID, f, "submit")
					}
				})
				return
			}
		}
	})
}

func (s *Shell) flowSection(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int, narrow bool) {
	switch sec.Display {
	case "hero":
		s.heroView(c, pal, plugin, id, f, sec, key)
	case "lanes":
		s.lanesView(c, pal, plugin, id, f, sec, key)
	case "timeline", "list":
		s.entriesView(c, pal, plugin, id, f, sec, key, narrow)
	case "diff":
		s.diffView(c, pal, plugin, id, f, sec, key)
	case "card":
		s.sectionCard(c, pal, plugin, id, f, sec, key, true)
	default:
		ui.Column(c).Key(key).Children(func() {
			settingsGroup(c, pal, "", func() { s.sectionView(c, pal, plugin, id, f, sec, narrow) })
		})
	}
}

// buttons draws a section's buttons; each sends its id. page says the
// section may hold the page's one 主要; a card in a list may not.
func (s *Shell) buttons(c *ui.Context, plugin, id string, f *settingsForm, fields []settingsField, sz btnSize, page bool) {
	for _, fd := range fields {
		if fd.Type != "button" || f.values[fd.ID] == nil {
			continue
		}
		s.schemaButton(c, plugin, id, f, fd, sz, page)
	}
}

// schemaButton is one button of a plugin schema where it stands. A place has
// one main action: the first button that asks for 主要 fills, and the rest
// stand beside it as 次要. What removes reads 危险, and asks once more in
// its own words before it acts. A row or a card (page false) holds no 主要.
func (s *Shell) schemaButton(c *ui.Context, plugin, id string, f *settingsForm, fd settingsField, sz btnSize, page bool) {
	label := fd.Label
	if label == "" {
		label = fd.ID
	}
	level := btnSecondary
	switch fd.Style {
	case "primary":
		if page && !f.mainUsed {
			level, f.mainUsed = btnPrimary, true
		}
	case "danger":
		level = btnDanger
		if f.confirm == fd.ID {
			label = "确认" + label
		}
	}
	if !pushButton(c, level, sz, label, !f.busy, tintNone).Key(fd.ID).Clicked() || f.busy {
		return
	}
	if fd.Style == "danger" && f.confirm != fd.ID {
		f.confirm = fd.ID
		return
	}
	f.confirm = ""
	s.submit(plugin, id, f, fd.ID)
}

// heroView heads a page: its title large in the serif, chips and a few
// lines under it, the section's selects and buttons on the right, and the
// caption as a line of news in the section's tone.
func (s *Shell) heroView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int) {
	t := c.Theme()
	ui.Column(c).Key(key).Gap(12).Padding(2, 2, 4).Children(func() {
		ui.Row(c).Gap(20).Wrap().AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).Basis(360).MinWidth(0).Gap(8).Children(func() {
				if sec.Title != "" {
					display(c, pal, sec.Title, 28).LineHeight(1.25).Selectable()
				}
				if len(sec.Chips) > 0 {
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() { chips(c, pal, sec.Chips) })
				}
				if sec.Description != "" {
					ui.Text(c, sec.Description).FontSize(13.5).LineHeight(1.6).TextColor(t.TextMuted).MaxWidth(680).Selectable()
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Shrink(0).Padding(4, 0, 0).Children(func() {
				for _, fd := range sec.Fields {
					v := f.values[fd.ID]
					if fd.Type != "select" || v == nil {
						continue
					}
					if ui.Select(c, &v.text, optionLabels(fd.Options)).Label(fd.Label).Disabled(f.busy).Width(220).Changed() {
						f.dirty, f.status = true, ""
						if fd.Action != "" && !f.busy {
							s.submit(plugin, id, f, fd.Action)
						}
					}
				}
				s.buttons(c, plugin, id, f, sec.Fields, btnM, true)
			})
		})
		if sec.Caption != "" {
			col := toneColor(c, pal, sec.Tone)
			ui.Row(c).Padding(4, 12, 4, 8).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Start).Radius(14).Background(col.Alpha(0.1)).Children(func() {
				dot(c, col)
				ui.Text(c, sec.Caption).FontSize(12.5).TextColor(t.Text.Mix(col, 0.25)).MinWidth(0).Selectable()
			})
		}
	})
}

// markedTone reports whether a card's tone is one the user has to notice:
// a card stuck, or waiting to be reviewed, keeps its color where the rest of
// the board is paper.
func markedTone(tone string) bool {
	return tone == "danger" || tone == "waiting"
}

// lanesView is a board: a lane per column, a dot of its tone in its head,
// its items as slips of paper that open when clicked. The lanes themselves
// are the page's own ground: a wash of color under every column makes the
// board read as four colors first and four columns second, so the color
// stays in the dot and in the cards that need it. Lanes wrap onto a second
// row on a narrow sheet.
func (s *Shell) lanesView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int) {
	t := c.Theme()
	ui.Column(c).Key(key).Gap(8).Children(func() {
		if sec.Title != "" || sec.Description != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(0, 2).Children(func() {
				ui.Text(c, sec.Title).FontSize(13).Bold()
				ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			})
		}
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
			for li, ln := range sec.Lanes {
				s.laneView(c, pal, plugin, id, f, ln, li)
			}
		})
	})
}

func (s *Shell) laneView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, ln lane, key int) {
	t := c.Theme()
	col := toneColor(c, pal, ln.Tone)
	ui.Column(c).Key(key).Grow(1).Basis(168).MinWidth(0).Gap(8).Padding(12, 8, 8).Radius(14, 14, 12, 12).
		Background(pal.code).Border(1, pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(2, 4, 4).Children(func() {
			dot(c, col)
			ui.Text(c, ln.Title).FontSize(13).FontWeight(600).SingleLine().Grow(1).MinWidth(0)
			count := len(ln.Items)
			if ln.Count != nil {
				count = *ln.Count
			}
			ui.Text(c, fmt.Sprint(count)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
		})
		if len(ln.Items) == 0 {
			ui.Text(c, ln.Empty).FontSize(12).TextColor(pal.subtle).TextAlign(ui.Center).Padding(16, 8)
		}
		for i, it := range ln.Items {
			s.laneItemView(c, pal, plugin, id, f, it, i, col)
		}
	})
}

func (s *Shell) laneItemView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, it laneItem, key int, laneCol ui.Color) {
	t := c.Theme()
	card := cardBox(c, pal, cardClick).Key(key).Gap(8).Padding(8, 12)
	// A card the user has to act on keeps its tone on its edge and its
	// ground; the others are paper, as every card on the page is.
	if markedTone(it.Tone) {
		card.Border(1, laneCol.Alpha(0.4)).Background(laneCol.Alpha(0.05))
	}
	if it.ID != "" {
		card.Cursor(ui.CursorPointer).Focusable().Label(it.Title)
		if card.Hovered() || card.FocusVisible() {
			card.Border(1, laneCol.Alpha(0.6)).Shadow(0, 6, 16, -6, pal.shadow.Alpha(2.5))
		}
	}
	card.Children(func() {
		if len(it.Chips) > 0 {
			ui.Row(c).Gap(4).Wrap().Children(func() { chips(c, pal, it.Chips) })
		}
		ui.Text(c, it.Title).FontSize(13).FontWeight(500).LineHeight(1.4).MaxLines(3).Ellipsis("…")
		if it.Note != "" {
			tone := it.Tone
			if tone == "" {
				tone = "waiting"
			}
			ui.Text(c, it.Note).FontSize(11.5).LineHeight(1.4).TextColor(toneColor(c, pal, tone).Mix(t.Text, 0.2)).MaxLines(2).Ellipsis("…")
		}
		if it.Person == "" && it.Caption == "" {
			return
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if it.Person != "" {
				person(c, pal, it.Person, 18)
				ui.Text(c, it.Person).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
			}
			ui.Spacer(c)
			if it.Caption != "" {
				ui.Text(c, it.Caption).FontSize(11).TextColor(pal.subtle).SingleLine().Shrink(0)
			}
		})
	})
	if it.ID != "" && card.Clicked() && !f.busy {
		s.submit(plugin, id, f, it.ID)
	}
}

// entriesView is a list (people, files) or a timeline: entries on a rail,
// each with a dot in its tone.
func (s *Shell) entriesView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int, narrow bool) {
	t := c.Theme()
	timeline := sec.Display == "timeline"
	cardBox(c, pal, cardPlain).Key(key).Padding(4, 0).Children(func() {
		if sec.Title != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 16, 4).Children(func() {
				ui.Text(c, sec.Title).FontSize(14).FontWeight(600)
				ui.Text(c, sec.Caption).FontSize(12).TextColor(pal.subtle)
			})
		}
		ui.Column(c).Children(func() {
			if len(sec.Entries) == 0 && sec.Description != "" {
				ui.Text(c, sec.Description).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 16)
			}
			last := len(sec.Entries) - 1
			for j, e := range sec.Entries {
				row := ui.Row(c).Key(j).Gap(12).AlignItems(ui.Start).Padding(8, 16)
				if timeline {
					first, end := j == 0, j == last
					row.Draw(func(p *ui.Painter, r ui.Rect) {
						top, bot := r.Y, r.Y+r.H
						if first {
							top = r.Y + 15
						}
						if end {
							bot = r.Y + 15
						}
						p.Fill(ui.Rect{X: r.X + 16 + 4.75, Y: top, W: 1.5, H: bot - top}, pal.hairline, 0)
					})
				}
				row.Children(func() {
					switch {
					case timeline:
						// design-value: 圆点: 半径是边长的一半
						ui.Box(c).Size(11, 11).Radius(5.5).Background(toneColor(c, pal, e.Tone)).Border(2, pal.content).Margin(2, 0, 0).Shrink(0)
					case e.Person != "":
						person(c, pal, e.Person, 28)
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, e.Title).FontSize(13).FontWeight(500)
							chips(c, pal, e.Chips)
							if timeline {
								ui.Spacer(c)
								ui.Text(c, e.Caption).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).SingleLine()
							}
						})
						if !timeline && e.Caption != "" {
							ui.Text(c, e.Caption).FontSize(11.5).TextColor(t.TextMuted)
						}
						if e.Text != "" {
							ui.Text(c, e.Text).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
						}
					})
				})
			}
		})
		// What the section adds under its history: the comment box a page
		// keeps at the foot of its timeline.
		if len(sec.Fields) > 0 {
			ui.Column(c).Padding(8, 12, 8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				s.sectionView(c, pal, plugin, id, f, settingsSection{Fields: sec.Fields}, narrow)
			})
		}
	})
}

// fileButtons is one changed file's actions: the first in the open (预览),
// the rest under ⋯ (并排、交付前、交付后、下载). A row of four buttons on
// every file is a wall of words.
func (s *Shell) fileButtons(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, fields []settingsField) {
	var buttons []settingsField
	for _, fd := range fields {
		if fd.Type == "button" && f.values[fd.ID] != nil {
			buttons = append(buttons, fd)
		}
	}
	if len(buttons) == 0 {
		return
	}
	s.schemaButton(c, plugin, id, f, buttons[0], btnS, false)
	if len(buttons) == 1 {
		return
	}
	iconButton(c, pal, icMore, "这个文件的其它操作", false).PopoverMenuButton(func(mn *ui.Menu) {
		for _, fd := range buttons[1:] {
			if mn.Item(fd.Label).Chosen() {
				s.submit(plugin, id, f, fd.ID)
			}
		}
	})
}

// diffView is one changed file: its path and change on a head with its
// buttons, then its lines, added on green and removed on red.
func (s *Shell) diffView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int) {
	t := c.Theme()
	cardBox(c, pal, cardPlain).Key(key).Clip().Children(func() {
		ui.Row(c).Padding(8, 12, 8, 12).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Icon(c, icFile).Size(14, 14).TextColor(t.TextMuted)
			ui.Text(c, sec.Title).Font(pal.mono).FontSize(12.5).FontWeight(500).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			chips(c, pal, sec.Chips)
			ui.Spacer(c)
			s.fileButtons(c, pal, plugin, id, f, sec.Fields)
		})
		if sec.Description != "" {
			ui.Text(c, sec.Description).FontSize(12).TextColor(t.TextMuted).Padding(0, 12, 8)
		}
		if len(sec.Lines) == 0 {
			return
		}
		ui.Column(c).Padding(4, 0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Background(pal.code).Children(func() {
			for j, ln := range sec.Lines {
				sign, col := " ", t.TextMuted
				row := ui.Row(c).Key(j).Gap(8).Padding(1, 12)
				switch ln.Op {
				case "add":
					sign, col = "+", pal.done
					row.Background(pal.done.Alpha(0.1))
				case "remove":
					sign, col = "-", t.Danger
					row.Background(t.Danger.Alpha(0.09))
				}
				row.Children(func() {
					ui.Text(c, sign).Font(pal.mono).FontSize(12).TextColor(col).Width(8).Shrink(0)
					ui.Text(c, ln.Text).Font(pal.mono).FontSize(12).LineHeight(1.55).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	})
}
