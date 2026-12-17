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
// page's breadcrumb. An introducing hero names no item, so the breadcrumb
// keeps the page's own name.
func pageHeroTitle(p settingsPage) string {
	for _, sec := range p.Sections {
		if sec.Display == "hero" && !sec.intro() {
			return sec.Title
		}
	}
	return ""
}

// intro reports whether a hero only introduces its page (还没有项目 over an
// empty one): it has neither chips nor controls of its own.
func (sec settingsSection) intro() bool {
	return sec.Display == "hero" && len(sec.Chips) == 0 && len(sec.Fields) == 0
}

// introPage is a page whose hero only introduces it: an empty state, as
// every empty page of the window is one. The mark, the title and the line
// stand centered over the form that starts it, and what comes after reads
// as plain steps under the form, not as a card as heavy as the form.
func (s *Shell) introPage(c *ui.Context, pal *palette, plugin string, ct sidecar.Contribution, f *settingsForm, hero settingsSection) {
	t := c.Theme()
	ui.Column(c).Key(ct.ID).AlignItems(ui.Center).Padding(24, 0).Children(func() {
		emptyState(c, icCloud, t.Accent, hero.Title, hero.Description, func() {
			ui.Column(c).Width(480).MaxWidthPercent(100).Gap(24).Children(func() {
				if f.err != "" {
					ui.Text(c, f.err).FontSize(13).TextColor(t.Danger).Selectable()
				}
				for i, sec := range f.page.Sections {
					if sec.Place == "main" {
						s.flowSection(c, pal, plugin, ct.ID, f, sec, i, false)
					}
				}
				for i, sec := range f.page.Sections {
					if sec.Place != "aside" || len(sec.Entries) == 0 {
						continue
					}
					ui.Column(c).Key(i).Gap(12).Padding(0, 4).Children(func() {
						if sec.Title != "" {
							ui.Text(c, sec.Title).FontSize(12).FontWeight(600).TextColor(t.TextMuted)
						}
						for j, e := range sec.Entries {
							ui.Row(c).Key(j).Gap(12).AlignItems(ui.Start).Children(func() {
								ui.Text(c, fmt.Sprint(j+1)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(pal.subtle).Width(12).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Text(c, e.Title).FontSize(13).FontWeight(500)
									if e.Text != "" {
										ui.Text(c, e.Text).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
									}
								})
							})
						}
					})
				}
				s.orgFoldersNote(c, pal, plugin, ct.ID)
			})
		})
	})
}

// orgFoldersNote is, on the organization's empty projects page, what the
// organization's folders in the sidebar are: the page says 还没有项目 while
// the sidebar lists 「季度报表」 under 组织项目, and the two are different
// things — a folder the organization shares, where tasks run as anywhere,
// and a project of Issues dealt to the members' bots.
func (s *Shell) orgFoldersNote(c *ui.Context, pal *palette, plugin, id string) {
	if plugin != cloisterPluginName || id != cloisterProjectsID {
		return
	}
	var names []string
	for _, w := range s.workspaces {
		if w.OwnerName() == plugin && s.scope.includes(w) {
			names = append(names, "「"+s.wsName(w)+"」")
		}
	}
	if len(names) == 0 {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Start).Padding(12, 12).Radius(radL).Background(pal.subtle.Alpha(0.06)).Children(func() {
		ui.Icon(c, icCloud).Size(14, 14).TextColor(pal.subtle).Shrink(0).Margin(2, 0, 0)
		ui.Text(c, "侧栏「组织项目」下的"+strings.Join(names, "、")+"是组织共享的文件夹，任务照常在那里开；这里新建的项目用来把 Issue 派给成员的 bot、评审交付。").
			FontSize(12.5).LineHeight(1.5).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
	})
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
	for _, sec := range secs {
		if sec.intro() {
			s.introPage(c, pal, plugin, ct, f, sec)
			return
		}
	}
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
			serifTitle(c, title, titleOpening)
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
		if sec.Title != "" && len(sec.Fields) == 0 && len(sec.Chips) == 0 && len(sec.Entries) == 0 && len(sec.Lines) == 0 && len(sec.Lanes) == 0 && !sec.Collapsible {
			// A section with only a title and a line heads the sections
			// under it (文件差异 over the files): a heading, not a card.
			ui.Column(c).Key(key).Gap(2).Padding(8, 2, 0).Children(func() {
				ui.Text(c, sec.Title).FontSize(14).FontWeight(600)
				if sec.Description != "" {
					ui.Text(c, sec.Description).FontSize(12).TextColor(c.Theme().TextMuted).Selectable()
				}
			})
			return
		}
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
	style := buttonStyle(fd.Style, label)
	level := btnSecondary
	switch style {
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
	if style == "danger" && f.confirm != fd.ID {
		f.confirm = fd.ID
		return
	}
	f.confirm = ""
	s.submit(plugin, id, f, fd.ID)
}

func (s *Shell) heroView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int) {
	t := c.Theme()
	board := plugin == cloisterPluginName && id == cloisterProjectsID
	header := ui.Column(c).Key(key).Gap(12).Padding(2, 2, 4)
	if board {
		header.Gap(8)
	}
	header.Children(func() {
		var project *settingsField
		if board {
			for i, fd := range sec.Fields {
				if fd.Type == "select" && fd.ID == "project_id" && f.values[fd.ID] != nil {
					project = &sec.Fields[i]
					break
				}
			}
		}
		renderSelect := func(fd settingsField) {
			v := f.values[fd.ID]
			if ui.Select(c, &v.text, optionLabels(fd.Options)).Label(fd.Label).Disabled(f.busy).Width(220).Changed() {
				f.dirty, f.status = true, ""
				if fd.Action != "" && !f.busy {
					s.submit(plugin, id, f, fd.Action)
				}
			}
		}
		row := ui.Row(c).Gap(20).Wrap().AlignItems(ui.Start)
		if board {
			row.Gap(8).AlignItems(ui.Center)
		}
		row.Children(func() {
			lead := ui.Column(c).Grow(1).Basis(360).MinWidth(0).Gap(8)
			if board {
				lead.Basis(220)
			}
			lead.Children(func() {
				if project != nil {
					ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
						renderSelect(*project)
						chips(c, pal, sec.Chips)
					})
					return
				}
				if board {
					if sec.Title != "" {
						heading(c, sec.Title, headingDetail).LineHeight(1.3).Selectable()
					}
					return
				}
				if sec.Title != "" {
					heading(c, sec.Title, headingDetail).LineHeight(1.3).Selectable()
				}
				if len(sec.Chips) > 0 {
					ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() { chips(c, pal, sec.Chips) })
				}
				if sec.Description != "" {
					ui.Text(c, sec.Description).FontSize(13.5).LineHeight(1.6).TextColor(t.TextMuted).MaxWidth(680).Selectable()
				}

			})
			actions := ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap()
			if board {
				actions.Shrink(1).MinWidth(0)
			} else {
				actions.Shrink(0).Padding(4, 0, 0)
			}
			actions.Children(func() {
				for _, fd := range sec.Fields {
					if fd.Type == "select" && f.values[fd.ID] != nil && (project == nil || fd.ID != project.ID) {
						renderSelect(fd)
					}
				}
				s.buttons(c, plugin, id, f, sec.Fields, btnM, true)
			})
		})
		if project != nil {
			if sec.Description != "" {
				ui.Row(c).Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
					summary, people, _ := strings.Cut(sec.Description, "\n")
					ui.Text(c, summary).FontSize(13).FontWeight(500).MinWidth(0).Selectable()
					if people != "" {
						ui.Text(c, people).FontSize(12.5).TextColor(t.TextMuted).MinWidth(0).Selectable()
					}
				})
			}
		} else if board && (len(sec.Chips) > 0 || sec.Description != "") {
			// The tags on one line, what the item is about under them from
			// the same left edge: beside the tags it hung in mid-air.
			if len(sec.Chips) > 0 {
				ui.Row(c).Gap(4).Wrap().MinWidth(0).Children(func() { chips(c, pal, sec.Chips) })
			}
			if sec.Description != "" {
				ui.Text(c, sec.Description).MaxWidth(680).MinWidth(0).FontSize(12.5).LineHeight(1.5).TextColor(t.TextMuted).Selectable()
			}
		}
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
		if plugin == cloisterPluginName && id == cloisterProjectsID && len(sec.Lanes) > 1 {
			active := 0
			for _, ln := range sec.Lanes {
				if !ln.emptyLane() {
					active++
				}
			}
			if active <= 2 {
				s.sparseBoard(c, pal, plugin, id, f, sec.Lanes)
				return
			}
		}
		// The organization's board stands its columns the height of the
		// page, every column's ground ending on the same line, so the board
		// reads as a grid and not as stacks of cards of different heights.
		// A page that scrolls is as tall as its fullest column; another
		// board's lanes are as tall as their cards.
		row := ui.Row(c).Key("lanes").Gap(8)
		n := float32(len(sec.Lanes))
		b := row.LayoutBounds()
		if plugin == cloisterPluginName && id == cloisterProjectsID && b.W >= n*168+(n-1)*8 {
			_, winH := c.Size()
			row.AlignItems(ui.Stretch).MinHeight(max(0, winH-gutter-pagePadFoot-4-b.Y))
		} else {
			row.Wrap().AlignItems(ui.Start)
		}
		row.Children(func() {
			for li, ln := range sec.Lanes {
				s.laneView(c, pal, plugin, id, f, ln, li, false)
			}
		})
	})
}

func (ln lane) emptyLane() bool {
	return len(ln.Items) == 0 && (ln.Count == nil || *ln.Count == 0)
}

// Preserve workflow order while folding adjacent empty stages into one row.
func (s *Shell) sparseBoard(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, lanes []lane) {
	for i := 0; i < len(lanes); {
		if !lanes[i].emptyLane() {
			s.laneView(c, pal, plugin, id, f, lanes[i], i, true)
			i++
			continue
		}
		start := i
		for i < len(lanes) && lanes[i].emptyLane() {
			i++
		}
		ui.Row(c).Key(start).Gap(16).Wrap().Padding(12, 16).Radius(radL).Border(1, pal.hairline).AlignItems(ui.Center).Children(func() {
			for _, ln := range lanes[start:i] {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					dot(c, toneColor(c, pal, ln.Tone))
					ui.Text(c, ln.Title).FontSize(12.5).TextColor(c.Theme().TextMuted)
					ui.Text(c, "0").FontSize(12).TextColor(pal.subtle)
				})
			}
		})
	}
}

func (s *Shell) laneView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, ln lane, key int, horizontal bool) {
	t := c.Theme()
	col := toneColor(c, pal, ln.Tone)
	board := plugin == cloisterPluginName && id == cloisterProjectsID
	laneBox := ui.Column(c).Key(key).MinWidth(0).Gap(8).Padding(12, 8, 8)
	if !horizontal {
		laneBox.Grow(1).Basis(168)
	}
	if board {
		laneBox.Radius(radL).Background(pal.subtle.Alpha(0.045))
	} else {
		laneBox.Radius(14, 14, 12, 12).Background(pal.code).Border(1, pal.hairline)
	}
	laneBox.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(2, 4, 4).Children(func() {
			dot(c, col)
			ui.Text(c, ln.Title).FontSize(13).FontWeight(600).SingleLine().Grow(1).MinWidth(0)
			count := len(ln.Items)
			if ln.Count != nil {
				count = *ln.Count
			}
			badge := ui.Text(c, fmt.Sprint(count)).FontSize(12).FontFeatures("tnum").TextColor(t.TextMuted)
			if board {
				// The dot says the lane's state; the count is a neutral number.
				badge.Background(pal.subtle.Alpha(0.1)).Padding(2, 8).Radius(radL)
			}
		})
		if len(ln.Items) == 0 {
			ui.Text(c, ln.Empty).FontSize(12).TextColor(pal.subtle).TextAlign(ui.Center).Padding(16, 8)
		}
		items := func() {
			for i, it := range ln.Items {
				s.laneItemView(c, pal, plugin, id, f, it, i, col, horizontal)
			}
		}
		if horizontal {
			ui.Row(c).Wrap().Gap(8).AlignItems(ui.Stretch).Children(items)
		} else {
			items()
		}
	})
}

func (s *Shell) laneItemView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, it laneItem, key int, laneCol ui.Color, horizontal bool) {
	t := c.Theme()
	card := cardBox(c, pal, cardClick).Key(key).Gap(8).Padding(8, 12)
	if plugin == cloisterPluginName && id == cloisterProjectsID {
		card.Radius(radL).Padding(12).Gap(8)
		if horizontal {
			card.Grow(1).Basis(240).MinWidth(0)
		}
	}
	// A card says how it stands once: by its tag when it has one, else by
	// its tone on its edge and in its reason. A tag, a colored edge and a
	// colored reason on one card are one state said three times. Its ground
	// stays paper, as every card on the page is, so one card in trouble does
	// not outweigh the lane.
	tagged := len(it.Chips) > 0
	if markedTone(it.Tone) && !tagged {
		card.Border(1, laneCol.Alpha(0.4))
	}
	if it.ID != "" {
		card.Cursor(ui.CursorPointer).Focusable().Label(it.Title)
		if card.Hovered() || card.FocusVisible() {
			card.Border(1, laneCol.Alpha(0.6)).Shadow(0, 6, 16, -6, pal.shadow.Alpha(2.5))
		}
	}
	card.Children(func() {
		if tagged {
			ui.Row(c).Gap(4).Wrap().Children(func() { chips(c, pal, it.Chips[:1]) })
		}
		ui.Text(c, it.Title).FontSize(13).FontWeight(500).LineHeight(1.4).MaxLines(3).Ellipsis("…")
		if it.Note != "" {
			tone := it.Tone
			if tone == "" {
				tone = "waiting"
			}
			ink := toneColor(c, pal, tone).Mix(t.Text, 0.2)
			if tagged {
				ink = t.TextMuted
			}
			ui.Text(c, it.Note).FontSize(11.5).LineHeight(1.4).TextColor(ink).MaxLines(2).Ellipsis("…")
		}
		caption := it.Caption
		if strings.Contains(caption, "/") {
			// A repository path can consume the entire lane. Keep the owner visible.
			ui.Text(c, caption).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0)
			caption = ""
		}
		if it.Person == "" && caption == "" {
			return
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if it.Person != "" {
				person(c, pal, it.Person, 18)
				ui.Text(c, it.Person).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
			}
			ui.Spacer(c)
			if caption != "" {
				deliverable(c, pal, caption, plugin == cloisterPluginName && id == cloisterProjectsID)
			}
		})
	})
	if it.ID != "" && card.Clicked() && !f.busy {
		s.submit(plugin, id, f, it.ID)
	}
}

// deliverable is a card's foot word. On the organization's board it is what
// the Issue hands in (文件, 答复, 代码), said as that — 交付文件 with a file's
// mark — so it does not read as a count, a state or a link.
func deliverable(c *ui.Context, pal *palette, caption string, board bool) {
	marks := map[string]*ui.SVG{"文件": icFileText, "答复": icChat, "代码": icFileCode}
	ic, known := marks[caption]
	if !board || !known {
		ui.Text(c, caption).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		return
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Tooltip("这条 Issue 交付的是" + caption).Children(func() {
		ui.Icon(c, ic).Size(12, 12).TextColor(pal.subtle)
		ui.Text(c, "交付"+caption).FontSize(11).TextColor(pal.subtle).SingleLine()
	})
}

// entriesView is a list (people, files) or a timeline: entries on a rail,
// each with a dot in its tone.
func (s *Shell) entriesView(c *ui.Context, pal *palette, plugin, id string, f *settingsForm, sec settingsSection, key int, narrow bool) {
	t := c.Theme()
	timeline := sec.Display == "timeline"
	cardBox(c, pal, cardPlain).Key(key).Padding(4, 0).Children(func() {
		if sec.Title != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 16, 4).Children(func() {
				heading(c, sec.Title, headingCard)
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
		// Keep the ⋯ slot, so 预览 stands in one column row under row.
		ui.Box(c).Size(30, 30).Shrink(0)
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
