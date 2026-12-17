package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/keybindings"
)

type shortcutRecorder struct {
	def     shortcutDef
	index   int
	key     chord
	pressed bool
	problem string
}

func (s *Shell) shortcutDialog(c *ui.Context, pal *palette) {
	r := s.keys.recorder
	if r == nil {
		return
	}
	open := true
	if r.pressed {
		r.pressed = false
		keys := slices.Clone(s.keys.bindings(r.def))
		if r.index == len(keys) {
			keys = append(keys, r.key)
		} else {
			keys[r.index] = r.key
		}
		switch {
		case slices.Index(keys, r.key) != r.index || slices.Contains(keys[r.index+1:], r.key):
			r.problem = tx("这个命令已使用该组合键")
		default:
			if err := s.keys.save(r.def, keys); err != nil {
				r.problem = tx(err.Error())
			} else {
				s.keys.recorder = nil
				c.Invalidate()
				return
			}
		}
	}
	ui.DialogBase(c, &open, func(back, panel ui.Element) {
		back.Background(black.Alpha(0.18))
		floatSurface(c, pal, panel.Width(380).MaxWidthPercent(90)).Padding(20).Gap(12).Label(tx("录制快捷键"))
		ui.Text(c, tx("录制 · ")+tx(r.def.title)).FontSize(15).Bold()
		well(c, pal).Padding(16).Focusable().AutoFocus().HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Key == ui.KeyEscape {
				return false
			}
			if !ev.Repeat && ev.Key != ui.KeyUnknown {
				r.key = chord{ev.Mods, ev.Key}
				r.pressed = true
			}
			return true
		}).Children(func() {
			ui.Text(c, tx("按下新的组合键即可保存，Esc 取消")).FontSize(13)
		})
		hint := tx("也可以连按两次 ⌘、⌃、⌥ 或 ⇧。按了没有反应，多半是被系统占用了。")
		if ui.Cmd == ui.Ctrl {
			hint = tx("也可以连按两次 Ctrl、Alt 或 Shift。按了没有反应，多半是被系统或其他应用占用了。")
		}
		ui.Text(c, hint).FontSize(12).TextColor(pal.subtle)
		if r.problem != "" {
			ui.Text(c, r.problem).FontSize(13).TextColor(pal.waiting)
		}
		if smallButton(c, btnSecondary, tx("取消")).Clicked() {
			open = false
		}
	})
	if !open {
		s.keys.recorder = nil
	}
}

var shortcutFilters = [...]struct {
	label string
	keep  func(*shortcutState, shortcutDef) bool
}{
	{"全部", func(*shortcutState, shortcutDef) bool { return true }},
	{"已修改", func(st *shortcutState, d shortcutDef) bool {
		return !slices.Equal(st.bindings(d), []chord{d.defaultKey})
	}},
	{"已禁用", func(st *shortcutState, d shortcutDef) bool { return len(st.bindings(d)) == 0 }},
	{"有冲突", func(st *shortcutState, d shortcutDef) bool {
		return slices.ContainsFunc(st.bindings(d), func(k chord) bool { return st.conflict(d.id, k) != "" || st.systemConflict(k) != "" })
	}},
}

// showShortcutFile hands keybindings.json to show, first writing an empty
// one when nothing was changed yet.
func (s *Shell) showShortcutFile(show func(string)) {
	if s.App == nil {
		return
	}
	path, err := keybindings.Ensure(s.App.Layout.Root)
	if err != nil {
		s.keys.problem, s.keys.failed = tx(err.Error()), ""
		return
	}
	s.loadShortcuts() // later changes build on the file just made
	go show(path)
}

func (s *Shell) shortcutSettings(c *ui.Context, pal *palette) {
	st := &s.keys
	s.checkSystemKeys()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.SearchField(c.Key("keys-search"), &st.query).Label(tx("筛选快捷键")).Placeholder(tx("查找命令或按键")).Grow(1).MinWidth(0)
		if iconButton(c, pal, icReload, tx("重新读取快捷键文件"), false).Clicked() {
			s.loadShortcuts()
		}
		if s.OpenPath != nil && iconButton(c, pal, icOpen, tx("用默认程序打开快捷键文件"), false).Clicked() {
			s.showShortcutFile(s.openDefault)
		}
		if s.Reveal != nil && iconButton(c, pal, icFolder, tx("在文件夹中显示快捷键文件"), false).Clicked() {
			s.showShortcutFile(s.Reveal)
		}
	})
	if st.problem != "" && st.failed == "" {
		ui.Text(c, st.problem).TextColor(pal.waiting).FontSize(13).Selectable()
	}
	words := strings.Fields(strings.ToLower(st.query))
	var rows []shortcutDef
	var counts [len(shortcutFilters)]int
	for _, d := range windowShortcuts {
		text := d.title + " " + d.id
		for _, k := range st.bindings(d) {
			text += " " + k.format(true) + " " + k.format(false)
		}
		if !matchesWords(words, text) {
			continue
		}
		for i, f := range shortcutFilters {
			if f.keep(st, d) {
				counts[i]++
				if i == st.filter {
					rows = append(rows, d)
				}
			}
		}
	}
	segmentTrack(c, pal, "keys-filter", func() {
		for i, f := range shortcutFilters {
			if segment(c, pal, i, fmt.Sprintf(tx("只看%s"), tx(f.label)), fmt.Sprintf("%s %d", tx(f.label), counts[i]), i == st.filter) {
				st.filter = i
			}
		}
	})
	settingsGroup(c, pal, tx("窗口快捷键"), func() {
		for _, d := range rows {
			keys := st.bindings(d)
			row := ui.Column(c).Key("shortcut:"+d.id).Gap(4).Padding(8, 12).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline)
			revealSetting(c, pal, row, "shortcut:"+d.id)
			row.Children(func() {
				update := func(next []chord) {
					if err := st.save(d, next); err != nil {
						st.problem, st.failed = tx(err.Error()), d.id
					}
				}
				ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx(d.title)).FontSize(13).FontWeight(500).Grow(1)
					if len(keys) == 0 {
						ui.Text(c, tx("已禁用")).FontSize(12).TextColor(pal.subtle)
					}
					for i, k := range keys {
						if smallButton(c, btnSecondary, k.format(true)).Key(k.format(false)).Label(tx("录制") + tx(d.title)).Tooltip(tx("重新录制")).Clicked() {
							st.recorder = &shortcutRecorder{def: d, index: i}
						}
						if len(keys) > 1 && smallIconButton(c, pal, icClose, tx("移除")+k.format(true)).Clicked() {
							update(slices.Delete(slices.Clone(keys), i, i+1))
						}
					}
					label := tx("添加")
					if len(keys) == 0 {
						label = tx("录制")
					}
					if smallButton(c, btnGhost, label).Label(label + tx(d.title)).Clicked() {
						st.recorder = &shortcutRecorder{def: d, index: len(keys)}
					}
					if len(keys) > 0 && smallButton(c, btnGhost, tx("禁用")).Label(tx("禁用")+tx(d.title)).Clicked() {
						update([]chord{})
					}
					if !slices.Equal(keys, []chord{d.defaultKey}) && smallButton(c, btnGhost, tx("重置")).Label(tx("重置")+tx(d.title)).Tooltip(tx("恢复 ")+d.defaultKey.format(true)).Clicked() {
						update(nil)
					}
				})
				if st.failed == d.id {
					ui.Text(c, st.problem).FontSize(12).TextColor(pal.waiting).Selectable()
				}
				for _, k := range keys {
					for _, msg := range []string{st.conflict(d.id, k), st.systemConflict(k)} {
						if msg != "" {
							ui.Text(c, msg).FontSize(12).TextColor(pal.waiting)
						}
					}
				}
			})
		}
		if len(rows) == 0 {
			ui.Text(c, tx("没有匹配的快捷键")).FontSize(13).Padding(12).TextColor(pal.subtle)
		}
	})
	ui.Text(c, tx("点击按键重新录制。更改只用于当前系统，保存在数据目录的 keybindings.json 中，其他系统的按键写在 platforms 里。直接改文件后，点上方的重新读取生效。")).FontSize(12).TextColor(pal.subtle)
}
