package shell

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
)

// Opening files in the user's own editors (用…打开), at the line at hand, and
// the settings that say which editors there are.

// openWithMenu adds 用…打开 to a menu: the default editor at once, and the
// others, the system's own choice and the settings under it.
func (s *Shell) openWithMenu(m *ui.Menu, path string, line int, folder bool) {
	def := fileops.DefaultEditor(s.settings.Files.Editors, s.settings.Files.DefaultEditor)
	if m.Item(fmt.Sprintf(tx("用 %s 打开"), def.Label)).Chosen() {
		s.launchEditor(def, path, line, folder)
	}
	m.Submenu(tx("用…打开"), func(m *ui.Menu) { s.editorItems(m, path, line, folder) })
}

func (s *Shell) editorItems(m *ui.Menu, path string, line int, folder bool) {
	for _, ed := range fileops.EffectiveEditors(s.settings.Files.Editors) {
		if m.Item(ed.Label).Chosen() {
			s.launchEditor(ed, path, line, folder)
		}
	}
	m.Separator()
	if s.OpenPath != nil && m.Item(tx("系统默认程序")).Chosen() {
		go s.openDefault(path)
	}
	if m.Item(tx("设置编辑器…")).Chosen() {
		s.page, s.prefs.tab = PageSettings, tabOther
	}
}

// previewOpenMenu is the menu of a preview's 用…打开.
func (s *Shell) previewOpenMenu(m *ui.Menu, fp *filePreviewState) {
	path := fp.path
	if s.Reveal != nil {
		if m.Item(tx("在文件夹中显示")).Chosen() {
			go s.Reveal(path)
		}
		m.Separator()
	}
	s.editorItems(m, path, fp.line, false)
}

func (s *Shell) launchEditor(ed fileops.ExternalEditor, path string, line int, folder bool) {
	launch := s.LaunchEditor
	if launch == nil {
		launch = fileops.Launch
	}
	go func() {
		if err := launch(ed, fileops.LaunchTarget{Path: path, Line: line, IsDir: folder}); err != nil {
			s.post(func() { s.notice = describe(err) })
		}
	}()
}

// editorForm is the settings' editors being changed: the one open, as typed
// so far, and which of their commands this computer has.
type editorForm struct {
	id, label, command string
	open               bool
	focus              bool
	err                string
	found              map[string]bool // by command
	looking            bool
}

// openWithSettings is the settings' group of the editors files open in.
func (s *Shell) openWithSettings(c *ui.Context, pal *palette) {
	if !s.localFiles() {
		return // the editors are this computer's, the settings another's
	}
	t, f := c.Theme(), &s.files.editors
	list := fileops.EffectiveEditors(s.settings.Files.Editors)
	def := fileops.DefaultEditor(list, s.settings.Files.DefaultEditor)
	save := func(list []fileops.ExternalEditor, def string) {
		st := s.settings
		st.Files.Editors, st.Files.DefaultEditor = list, def
		s.settings = st
		s.saveSettings(st)
	}
	s.collapsibleGroup(c, pal, "other:editors", tx("用…打开"), fmt.Sprintf(tx("默认 %s"), def.Label), false, func() {
		s.lookForEditors(list)
		for i, ed := range list {
			if f.open && f.id == ed.ID {
				s.editorRow(c, pal, list, func(list []fileops.ExternalEditor) { save(list, def.ID) })
				continue
			}
			ui.Row(c).Key("editor:"+ed.ID).Padding(8, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Text(c, ed.Label).FontSize(13).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				ui.Text(c, ed.Command).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if found, known := f.found[ed.Command]; known && !found {
					ui.Text(c, tx("没有找到")).FontSize(12).TextColor(pal.waiting).Shrink(0)
				}
				ui.Spacer(c)
				if ed.ID == def.ID {
					tag(c, pal, tx("默认"))
				} else if smallButton(c, btnGhost, tx("设为默认")).Label(fmt.Sprintf(tx("把 %s 设为默认"), ed.Label)).Clicked() {
					save(list, ed.ID)
				}
				if smallIconButton(c, pal, icPencil, fmt.Sprintf(tx("修改 %s"), ed.Label)).Clicked() {
					*f = editorForm{open: true, focus: true, id: ed.ID, label: ed.Label, command: ed.Command, found: f.found}
				}
				if len(list) > 1 && smallIconButton(c, pal, icClose, fmt.Sprintf(tx("移除 %s"), ed.Label)).Clicked() {
					save(slices.Delete(slices.Clone(list), i, i+1), def.ID)
				}
			})
		}
		if f.open && f.id == "" {
			s.editorRow(c, pal, list, func(list []fileops.ExternalEditor) { save(list, def.ID) })
		}
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			if usableButton(c, btnSecondary, tx("添加编辑器"), len(list) < fileops.MaxExternalEditors && !f.open).Clicked() && len(list) < fileops.MaxExternalEditors && !f.open {
				*f = editorForm{open: true, focus: true, found: f.found}
			}
			ui.Text(c, tx("命令里可以用 {file}、{line}、{col} 表示文件、行号和列号")).FontSize(12).TextColor(pal.subtle).Shrink(1).MinWidth(0)
		})
	})
}

// editorRow is an editor being added or changed.
func (s *Shell) editorRow(c *ui.Context, pal *palette, list []fileops.ExternalEditor, save func([]fileops.ExternalEditor)) {
	f := &s.files.editors
	ui.Column(c).Key("editor-form").Padding(8, 16).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		done := false
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			name := textField(c, pal, &f.label, btnM, true).Placeholder(tx("名称")).Label(tx("编辑器名称")).Width(140)
			command := textField(c, pal, &f.command, btnM, true).Placeholder(tx("命令，比如 code 或 /路径/编辑器 {file}")).Label(tx("编辑器命令")).Grow(1).MinWidth(0)
			if f.focus {
				name.Focus()
				f.focus = false
			}
			done = name.Submitted() || command.Submitted()
			done = button(c, btnPrimary, tx("保存编辑器")).Clicked() || done
			if button(c, btnGhost, tx("取消")).Clicked() {
				f.open = false
			}
		})
		if f.err != "" {
			ui.Text(c, f.err).FontSize(12).TextColor(c.Theme().Danger)
		}
		if !done {
			return
		}
		ed := fileops.ExternalEditor{ID: f.id, Label: strings.TrimSpace(f.label), Command: strings.TrimSpace(f.command)}
		switch err := fileops.ValidateEditorCommand(ed.Command); {
		case ed.Label == "":
			f.err = tx("给它起个名称")
			return
		case err != nil:
			f.err = describe(err)
			return
		}
		list = slices.Clone(list)
		i := slices.IndexFunc(list, func(e fileops.ExternalEditor) bool { return e.ID == ed.ID })
		if i >= 0 {
			list[i] = ed
		} else {
			for n := 1; ed.ID == "" || slices.ContainsFunc(list, func(e fileops.ExternalEditor) bool { return e.ID == ed.ID }); n++ {
				ed.ID = fmt.Sprint("custom", n)
			}
			list = append(list, ed)
		}
		*f = editorForm{found: f.found}
		save(list)
	})
}

// lookForEditors finds out, off the UI thread, which commands there are.
func (s *Shell) lookForEditors(list []fileops.ExternalEditor) {
	f := &s.files.editors
	if f.looking {
		return
	}
	var ask []string
	for _, ed := range list {
		if _, known := f.found[ed.Command]; !known {
			ask = append(ask, ed.Command)
		}
	}
	if len(ask) == 0 {
		return
	}
	f.looking = true
	go func() {
		found := map[string]bool{}
		for _, cmd := range ask {
			_, found[cmd] = fileops.DetectEditor(cmd)
		}
		s.post(func() {
			f.looking = false
			if f.found == nil {
				f.found = map[string]bool{}
			}
			for cmd, ok := range found {
				f.found[cmd] = ok
			}
		})
	}()
}
