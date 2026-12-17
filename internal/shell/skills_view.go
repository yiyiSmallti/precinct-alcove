package shell

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// The 「技能」 page: the skills of the personal context, of the current
// workspace's .agents/skills, and the ones the plugins here bring; one of
// them read as a file tree beside its files. A runtime loads a skill with
// `/name` (App.RuntimeCommands), so a change here is in effect from the next
// turn on: the roots are read again for each launch and for each 「/」 menu.
const pageSkills = "skills"

// skillsState is the skills page's own state.
type skillsState struct {
	distribution *distribution
	share        *skillShareUI // 分享, while its dialog is open

	list    []app.Skill
	loaded  bool
	loading bool
	err     string

	query  string // the search field
	filter int    // 0: all, 1: personal, 2: the workspace, 3: a plugin's
	sel    string // the skill shown, by folder
	// selKey names the skill shown, so that it is found again after its
	// folder moved (a skill turned off goes into .disabled).
	selName, selScope, selPlugin string

	files   []app.SkillFile
	file    string // the file shown, relative to the skill's folder
	text    string
	fileErr string
	filesOf string // the skill files were listed for

	confirm string // the skill whose delete waits for a second click

	// The new-skill form, open while creating.
	creating bool
	newName  string
	newDesc  string
	newScope int // 0: the workspace, 1: personal
	newBusy  bool
	newErr   string
}

// openSkills shows the skills page.
func (s *Shell) openSkills() {
	s.page = pageSkills
	s.ensureSkills()
}

// ensureSkills reads the skills once per visit and after a change.
func (s *Shell) ensureSkills() {
	if s.skills.loaded || s.skills.loading {
		return
	}
	s.loadSkills()
}

// loadSkills reads the skills off the UI thread.
func (s *Shell) loadSkills() {
	if s.App == nil || s.skills.loading {
		return
	}
	s.skills.loading = true
	wsID := s.curWS
	go func() {
		list, err := s.App.Skills(wsID)
		s.post(func() {
			s.skills.loading, s.skills.loaded = false, true
			if err != nil {
				s.skills.err = tx("技能没读出来：") + describe(err)
				return
			}
			s.skills.err = ""
			s.skills.list = list
			s.skills.resolveSelection()
		})
	}()
}

// refreshSkills reads the skills again after one changed.
func (s *Shell) refreshSkills() {
	s.skills.loaded, s.skills.loading = false, false
	s.loadSkills()
}

// resolveSelection finds the shown skill among the ones just read again: a
// skill turned off or on has another folder, and the page keeps showing it.
func (st *skillsState) resolveSelection() {
	if st.selName == "" {
		st.sel, st.files, st.file, st.text, st.fileErr, st.filesOf = "", nil, "", "", "", ""
		return
	}
	for _, sk := range st.list {
		if sk.Name == st.selName && sk.Scope == st.selScope && sk.Plugin == st.selPlugin {
			st.sel = sk.Dir
			return
		}
	}
	st.selName, st.selScope, st.selPlugin = "", "", ""
	st.sel, st.files, st.file, st.text, st.fileErr, st.filesOf = "", nil, "", "", "", ""
}

// rememberSelection makes sk the shown one.
func (st *skillsState) rememberSelection(sk app.Skill) {
	st.sel, st.selName, st.selScope, st.selPlugin = sk.Dir, sk.Name, sk.Scope, sk.Plugin
}

// selectSkill shows a skill and reads the file named (SKILL.md first).
func (s *Shell) selectSkill(sk app.Skill) {
	s.skills.rememberSelection(sk)
	s.skills.file = "SKILL.md"
	s.skills.files, s.skills.filesOf, s.skills.fileErr = nil, "", ""
	s.skills.text = ""
	dir := sk.Dir
	go func() {
		files, err := s.App.SkillFiles(dir)
		s.post(func() {
			if s.skills.sel != dir {
				return
			}
			if err != nil {
				s.skills.fileErr = describe(err)
			}
			s.skills.files, s.skills.filesOf = files, dir
			if err != nil {
				s.skills.files = nil
			}
		})
	}()
	s.readSkillFile(dir, "SKILL.md")
}

// readSkillFile shows one file of the skill at dir.
func (s *Shell) readSkillFile(dir, rel string) {
	s.skills.file, s.skills.text, s.skills.fileErr = rel, "", ""
	go func() {
		text, err := s.App.SkillFileText(dir, rel)
		s.post(func() {
			if s.skills.sel != dir || s.skills.file != rel {
				return
			}
			if err != nil {
				s.skills.fileErr = describe(err)
				return
			}
			s.skills.text = text
		})
	}()
}

// setSkillEnabled turns a skill on or off and reads the list again.
func (s *Shell) setSkillEnabled(sk app.Skill, on bool) {
	scope, plugin, dir, name := sk.Scope, sk.Plugin, sk.Dir, sk.Name
	go func() {
		err := s.App.SetSkillEnabled(scope, plugin, dir, name, on)
		s.post(func() {
			if err != nil {
				if on {
					s.notice = tx("没能启用这个技能：") + describe(err)
				} else {
					s.notice = tx("没能停用这个技能：") + describe(err)
				}
				return
			}
			s.refreshSkills()
		})
	}()
}

// deleteSkill moves a skill to the trash and reads the list again.
func (s *Shell) deleteSkill(sk app.Skill) {
	scope, plugin, dir := sk.Scope, sk.Plugin, sk.Dir
	go func() {
		err := s.App.DeleteSkill(scope, plugin, dir)
		s.post(func() {
			if err != nil {
				s.notice = tx("没能删除这个技能：") + describe(err)
				return
			}
			if s.skills.selName == sk.Name && s.skills.selScope == scope && s.skills.selPlugin == plugin {
				s.skills.selName, s.skills.selScope, s.skills.selPlugin = "", "", ""
			}
			s.refreshSkills()
		})
	}()
}

// importSkillFrom asks for a folder or a .zip and copies the skill in.
func (s *Shell) importSkillFrom(scope string, pick func() (string, error)) {
	if pick == nil {
		return
	}
	go func() {
		path, err := pick()
		if err != nil || path == "" {
			return
		}
		dir, err := s.App.ImportSkill(scope, s.curWS, path)
		s.post(func() {
			if err != nil {
				s.notice = tx("没能导入这个技能：") + describe(err)
				return
			}
			s.refreshSkills()
			s.readSkillFile(dir, "SKILL.md")
		})
	}()
}

// createSkill makes the skill the form describes and shows it.
func (s *Shell) createSkill() {
	st := &s.skills
	scope := app.SkillWorkspace
	if st.newScope == 1 {
		scope = app.SkillPersonal
	}
	name, desc := strings.TrimSpace(st.newName), strings.TrimSpace(st.newDesc)
	if name == "" {
		st.newErr = tx("先给它起个名字，例如 quarter-report")
		return
	}
	st.newBusy = true
	wsID := s.curWS
	go func() {
		dir, err := s.App.CreateSkill(scope, wsID, name, desc)
		s.post(func() {
			st.newBusy = false
			if err != nil {
				st.newErr = describe(err)
				return
			}
			st.creating, st.newName, st.newDesc, st.newErr = false, "", "", ""
			st.rememberSelection(app.Skill{Name: name, Scope: scope, Dir: dir})
			s.refreshSkills()
			s.readSkillFile(dir, "SKILL.md")
		})
	}()
}

// skillsView is the 技能 page: the list at the left, the chosen skill's
// files and text at the right.
func (s *Shell) skillsView(c *ui.Context, pal *palette) {
	s.ensureSkills()
	st := &s.skills
	pageHeader(c, pal, head{mark: func() { headIcon(c, icSparkle) }, title: tx("技能"), actions: func() {
		scope := app.SkillWorkspace
		if st.newScope == 1 {
			scope = app.SkillPersonal
		}
		if button(c, btnSecondary, tx("分发与 Git")).Clicked() {
			s.openSkillDistribution(nil)
		}
		if button(c, btnSecondary, tx("分享")).Label(tx("分享技能")).Clicked() {
			s.openSkillShare(shareTabSend, nil)
		}
		s.importButton(c, pal, scope)
		if button(c, btnPrimary, tx("新建")).Clicked() && !st.newBusy {
			st.creating, st.newErr = true, ""
		}
	}})
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		s.skillsList(c, pal)
		s.skillsDetail(c, pal)
	})
	s.skillCreateDialog(c, pal)
	s.skillDistribution(c, pal)
	s.skillShareDialog(c, pal)
}

// skillsList is the left column: the skills by scope, searched.
func (s *Shell) skillsList(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.skills
	shown := make([]app.Skill, 0, len(st.list))
	q := strings.ToLower(strings.TrimSpace(st.query))
	for _, sk := range st.list {
		if q != "" && !strings.Contains(strings.ToLower(sk.Name+" "+sk.Description), q) {
			continue
		}
		switch st.filter {
		case 1:
			if sk.Scope != app.SkillPersonal {
				continue
			}
		case 2:
			if sk.Scope != app.SkillWorkspace {
				continue
			}
		case 3:
			if sk.Scope != app.SkillPlugin {
				continue
			}
		}
		shown = append(shown, sk)
	}
	ui.Column(c).Width(320).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12, 4).Children(func() {
			ui.SearchField(c, &st.query).Label(tx("搜索技能")).Placeholder(tx("搜索技能")).Grow(1)
		})
		ui.Row(c).Padding(4, 12).Gap(4).Wrap().Children(func() {
			for i, label := range []string{"全部", "个人", "当前工作区", "插件"} {
				label = tx(label)
				chip := chipButton(c, pal, fmt.Sprintf("skill-filter:%d", i), label, st.filter == i)
				chip.Children(func() {
					txt := ui.Text(c, label).FontSize(11.5)
					if st.filter != i {
						txt.TextColor(t.TextMuted)
					}
				})
				if chip.Clicked() {
					st.filter = i
				}
			}
		})
		if st.err != "" {
			ui.Row(c).Padding(4, 12).Children(func() { errorNote(c, st.err) })
			return
		}
		if st.loading && !st.loaded {
			ui.Row(c).Padding(16, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, tx("正在读技能…")).FontSize(12.5).TextColor(t.TextMuted)
			})
			return
		}
		if len(shown) == 0 {
			ui.Column(c).Padding(28, 20).Gap(4).Children(func() {
				title := tx("还没有技能")
				if q != "" {
					title = fmt.Sprintf(tx("没有找到「%s」"), strings.TrimSpace(st.query))
				}
				ui.Text(c, title).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, tx("技能是一个放着 SKILL.md 的文件夹，在对话里用 /名字 调用。")).FontSize(12).TextColor(pal.subtle).LineHeight(1.5)
			})
			return
		}
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(4, 8, 12).Gap(1).Children(func() {
				lastScope, lastPlugin := "", ""
				for _, sk := range shown {
					switch {
					case sk.Scope != lastScope || (sk.Scope == app.SkillPlugin && sk.Plugin != lastPlugin):
						title := scopeTitleOf(sk.Scope)
						if sk.Scope == app.SkillPlugin {
							title = fmt.Sprintf(tx("插件 · %s"), s.packageTitle(sk.Plugin))
						}
						sectionLabel(c, title)
						lastScope, lastPlugin = sk.Scope, sk.Plugin
					}
					if s.skillRow(c, pal, sk, st.sel == sk.Dir) {
						s.selectSkill(sk)
					}
				}
			})
		})
	})
}

// skillSwitchText is the label and the tip of a skill's switch, as it stands.
func skillSwitchText(on bool, name string) (label, tip string) {
	if on {
		return fmt.Sprintf(tx("停用技能 %s"), name), tx("停用这个技能")
	}
	return fmt.Sprintf(tx("启用技能 %s"), name), tx("启用这个技能")
}

// scopeTitleOf is a skill scope's heading.
func scopeTitleOf(scope string) string {
	switch scope {
	case app.SkillWorkspace:
		return tx("当前工作区")
	case app.SkillPersonal:
		return tx("个人")
	}
	return tx("插件")
}

// skillRow is one skill in the list; it reports a click.
func (s *Shell) skillRow(c *ui.Context, pal *palette, sk app.Skill, sel bool) bool {
	t := c.Theme()
	r := ui.Row(c).Key("skill:"+sk.Scope+":"+sk.Plugin+":"+sk.Dir).Height(40).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Focusable().Label(sk.Name).Transition(fade)
	if sel {
		r.Background(pal.selected)
	} else if r.Hovered() {
		r.Background(pal.hover)
	}
	r.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, sk.Name).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if sk.Scope == app.SkillPlugin {
					tag(c, pal, tx("只读"))
				}
				if len(sk.Problems) > 0 && sk.Enabled {
					ui.Icon(c, icAlert).Size(12, 12).TextColor(t.Danger).Shrink(0).Tooltip(strings.Join(sk.Problems, "\n"))
				}
			})
			if sk.Description != "" {
				line := sk.Description
				if !sk.Enabled {
					line = fmt.Sprintf(tx("已停用 · %s"), line)
				}
				ui.Text(c, line).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			}
		})
		on := sk.Enabled
		label, tip := skillSwitchText(on, sk.Name)
		sw := toggle(c, &on).Label(label)
		sw.Tooltip(tip)
		if on != sk.Enabled {
			s.setSkillEnabled(sk, on)
		}
	})
	return r.Clicked()
}

// skillsDetail is the right column: the skill's name, what is wrong with it,
// its files at the left and the chosen file at the right.
func (s *Shell) skillsDetail(c *ui.Context, pal *palette) {
	t := c.Theme()
	st := &s.skills
	var sk *app.Skill
	for i := range st.list {
		if st.list[i].Dir == st.sel {
			sk = &st.list[i]
			break
		}
	}
	if sk == nil {
		ui.Column(c).Grow(1).Basis(0).Children(func() {
			emptyState(c, icSparkle, t.Accent, tx("选一个技能"), tx("左边列出这个工作区能用的技能；点开一个可以看它的文件，停用它，或删掉它。"), func() {
				if button(c, btnSecondary, tx("新建技能")).Clicked() {
					st.creating, st.newErr = true, ""
				}
			})
		})
		return
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		s.skillHeader(c, pal, *sk)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			s.skillFileTree(c, pal, *sk)
			s.skillReader(c, pal, *sk)
		})
	})
}

// skillHeader is the skill's name and what can be done with it.
func (s *Shell) skillHeader(c *ui.Context, pal *palette, sk app.Skill) {
	t := c.Theme()
	ui.Column(c).Shrink(0).Gap(8).Padding(20, 24, 16).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					heading(c, sk.Name, headingDetail)
					scope := scopeTitleOf(sk.Scope)
					if sk.Scope == app.SkillPlugin {
						scope = fmt.Sprintf(tx("插件 · %s"), s.packageTitle(sk.Plugin))
					}
					tag(c, pal, scope)
					if !sk.Enabled {
						tag(c, pal, tx("已停用"))
					}
				})
				if sk.Description != "" {
					ui.Text(c, sk.Description).FontSize(12.5).TextColor(t.TextMuted).LineHeight(1.5).MaxLines(3).Ellipsis("…")
				}
			})
			ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
				if smallButton(c, btnSecondary, tx("安装或导出")).Clicked() {
					s.openSkillDistribution(&sk)
				}
				if sk.Scope != app.SkillPlugin && smallButton(c, btnSecondary, tx("分享")).Label(fmt.Sprintf(tx("分享技能 %s"), sk.Name)).Clicked() {
					s.openSkillShare(shareTabSend, &sk)
				}
				on := sk.Enabled
				label, tip := skillSwitchText(on, sk.Name)
				sw := toggle(c, &on).Label(label)
				sw.Tooltip(tip)
				if on != sk.Enabled {
					s.setSkillEnabled(sk, on)
				}
				if s.Reveal != nil {
					if iconButton(c, pal, icFolder, tx("在 Finder 中显示"), false).Clicked() {
						dir := sk.Dir
						go s.Reveal(dir)
					}
				}
				if sk.Scope != app.SkillPlugin {
					s.skillMoreMenu(c, pal, sk)
				}
			})
		})
		if len(sk.Problems) > 0 {
			ui.Column(c).Gap(4).Padding(8, 8).Radius(radL).Background(t.Danger.Alpha(0.07)).Children(func() {
				ui.Text(c, tx("诊断")).FontSize(11.5).FontWeight(600).TextColor(t.Danger)
				for _, p := range sk.Problems {
					ui.Text(c, "· "+p).FontSize(12).TextColor(t.Danger).Selectable().LineHeight(1.45)
				}
				if sk.Scope == app.SkillPlugin {
					ui.Text(c, tx("插件带来的技能改不了内容，可以停用，或换掉那个插件。")).FontSize(11.5).TextColor(t.TextMuted)
				}
			})
		}
		// The path inside its scope, which is what names it; the whole one
		// on hover (and 在 Finder 中显示 opens it).
		ui.Text(c, s.skillRelPath(sk)).FontSize(11).TextColor(pal.subtle).SingleLine().Ellipsis("…").Selectable().Tooltip(sk.Dir)
	})
}

// skillRelPath is a skill's folder inside its scope: quarter-report, or the
// plugin's package-relative folder, and .disabled/… for one turned off. An
// unknown root leaves the whole path.
func (s *Shell) skillRelPath(sk app.Skill) string {
	root := ""
	if s.App != nil {
		root = s.App.SkillRoot(sk.Scope, sk.Plugin, s.curWS)
	}
	if root != "" {
		if rel, err := filepath.Rel(root, sk.Dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return shortDir(sk.Dir)
}

// skillMoreMenu is 更多: 删除, asking once more before the folder goes to
// the trash. A plugin's skill has no menu: it is turned off, not deleted.
func (s *Shell) skillMoreMenu(c *ui.Context, pal *palette, sk app.Skill) {
	st := &s.skills
	if st.confirm == sk.Dir {
		if smallButton(c, btnSecondary, tx("不删")).Clicked() {
			st.confirm = ""
		}
		if smallButton(c, btnDanger, tx("确认删除")).Label(fmt.Sprintf(tx("确认删除技能 %s"), sk.Name)).Clicked() {
			st.confirm = ""
			s.deleteSkill(sk)
		}
		return
	}
	iconButton(c, pal, icMore, tx("更多"), false).PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("删除技能…")).Chosen() {
			st.confirm = sk.Dir
		}
	})
}

// skillFileTree is the skill's files beside its text.
func (s *Shell) skillFileTree(c *ui.Context, pal *palette, sk app.Skill) {
	t := c.Theme()
	st := &s.skills
	ui.Column(c).Width(190).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Height(32).Padding(0, 12).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, tx("文件")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted)
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(4, 4, 12).Gap(1).Children(func() {
				if st.filesOf != sk.Dir {
					ui.Row(c).Padding(8, 4).Children(func() { ui.Spinner(c) })
					return
				}
				for _, f := range st.files {
					label := f.Path
					depth := strings.Count(f.Path, "/")
					r := ui.Row(c).Key("skill-file:"+f.Path).Height(26).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(radM).Label(f.Path)
					r.Padding(0, float32(8+min(depth, 4)*10))
					if !f.Dir {
						r.Cursor(ui.CursorPointer).Focusable().Transition(fade)
						if st.file == f.Path {
							r.Background(pal.selected)
						} else if r.Hovered() {
							r.Background(pal.hover)
						}
					}
					r.Children(func() {
						txt := ui.Text(c, label).FontSize(12).SingleLine().Ellipsis("…")
						if f.Dir {
							txt.TextColor(t.TextMuted)
						}
						if !f.Dir && st.file == f.Path {
							txt.FontWeight(500)
						}
					})
					if !f.Dir && r.Clicked() {
						s.readSkillFile(sk.Dir, f.Path)
					}
				}
			})
		})
	})
}

// skillReader is the chosen file: markdown rendered, anything else as text.
func (s *Shell) skillReader(c *ui.Context, pal *palette, sk app.Skill) {
	t := c.Theme()
	st := &s.skills
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		ui.Row(c).Height(32).Padding(0, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, st.file).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if smallIconButton(c, pal, icReload, tx("重新读取")).Clicked() {
				if st.file != "" {
					s.readSkillFile(sk.Dir, st.file)
				}
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(20, 24, 40).MaxWidth(colW).Gap(12).Children(func() {
				switch {
				case st.fileErr != "":
					errorNote(c, st.fileErr)
				case st.file == "":
					ui.Text(c, tx("在左边选一个文件")).FontSize(12.5).TextColor(t.TextMuted)
				case st.text == "":
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						ui.Text(c, tx("正在读取…")).FontSize(12.5).TextColor(t.TextMuted)
					})
				case strings.HasSuffix(strings.ToLower(st.file), ".md"):
					s.skillMarkdown(c, pal, st.text)
				default:
					codeBox(c, pal, st.text, true)
				}
			})
		})
	})
}

// skillMarkdown renders a markdown file of a skill: its frontmatter as
// metadata, its text as a page reads.
func (s *Shell) skillMarkdown(c *ui.Context, pal *palette, text string) {
	t := c.Theme()
	meta, body := splitFrontMatter(text)
	if len(meta) > 0 {
		ui.Column(c).Gap(4).Padding(0, 0, 8).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, tx("元数据")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted)
			for _, kv := range meta {
				ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
					ui.Text(c, kv[0]).FontSize(12).Font(pal.mono).TextColor(pal.subtle).Width(96).Shrink(0)
					ui.Text(c, kv[1]).FontSize(12.5).Selectable().Grow(1).MinWidth(0)
				})
			}
		})
	}
	if strings.TrimSpace(body) == "" {
		ui.Text(c, tx("这个文件只有元数据。")).FontSize(12.5).TextColor(t.TextMuted)
		return
	}
	markdown.View(c, body, pal.md)
}

// splitFrontMatter is a markdown file's frontmatter fields in order, and the
// text after them; a file without frontmatter has none.
func splitFrontMatter(text string) ([][2]string, string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil, text
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil, text
	}
	var out [][2]string
	for _, line := range strings.Split(rest[:end], "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		out = append(out, [2]string{strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)})
	}
	return out, rest[end+len("\n---"):]
}

// skillCreateDialog is 新建技能: a name, a sentence on what it is for, and
// which scope it goes in.
func (s *Shell) skillCreateDialog(c *ui.Context, pal *palette) {
	st := &s.skills
	if !st.creating {
		return
	}
	t := c.Theme()
	open := true
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.28)).AlignItems(ui.Center).Justify(ui.Center).Padding(24)
		panel.Key("skill-create").Width(480).MaxWidthPercent(90).Radius(14).
			Background(pal.content).Border(1, pal.hairline).
			Shadow(0, 24, 60, -12, black.Alpha(0.3)).Clip().Label(tx("新建技能"))
		ui.Column(c).Padding(16, 20, 16).Gap(12).Children(func() {
			heading(c, tx("新建技能"), headingCard)
			ui.Text(c, tx("技能是一个放着 SKILL.md 的文件夹，在对话里用 /名字 调用它。")).FontSize(12).TextColor(t.TextMuted).LineHeight(1.5)
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, tx("名字")).FontSize(12).TextColor(t.TextMuted)
				textField(c, pal, &st.newName, btnM, !st.newBusy).Label(tx("技能名")).Placeholder("quarter-report")
			})
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, tx("做什么")).FontSize(12).TextColor(t.TextMuted)
				areaField(c, pal, &st.newDesc, btnM, !st.newBusy).Label(tx("技能描述")).Lines(3, 10).Placeholder(tx("把 data/ 下的报表汇总成一份季度报告"))
			})
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, tx("放在")).FontSize(12).TextColor(t.TextMuted)
				segmentPick(c, pal, "skill-scope", tx("放在哪里"), &st.newScope, tx("当前工作区"), tx("个人"))
			})
			if st.newErr != "" {
				errorNote(c, st.newErr)
			}
		})
		ui.Row(c).Gap(8).Padding(12, 20).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			if st.newBusy {
				ui.Spinner(c)
			}
			if usableButton(c, btnSecondary, tx("取消"), !st.newBusy).Clicked() && !st.newBusy {
				st.creating = false
			}
			if usableButton(c, btnPrimary, tx("创建"), !st.newBusy).Clicked() && !st.newBusy {
				s.createSkill()
			}
		})
	})
	if !open && !st.newBusy {
		st.creating = false
	}
}

// importButton is 导入: a folder with a skill, a .zip of one, or a link.
func (s *Shell) importButton(c *ui.Context, pal *palette, scope string) {
	t := c.Theme()
	btn := ui.Row(c).Key("skill-import").Height(btnS.h).Padding(0, 8, 0, 8).Gap(4).AlignItems(ui.Center).Radius(radL).
		Border(1, pal.edge).Cursor(ui.CursorPointer).Focusable().Label(tx("导入技能")).Transition(fade)
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	btn.Children(func() {
		ui.Text(c, tx("导入")).FontSize(btnS.font)
		ui.Icon(c, icChevron).Size(12, 12).TextColor(t.TextMuted)
	})
	btn.PopoverMenuButton(func(m *ui.Menu) { s.skillImportMenu(m, scope) })
}

// skillImportMenu is the import choices of the page.
func (s *Shell) skillImportMenu(m *ui.Menu, scope string) {
	if s.PickFolder != nil && m.Item(tx("从文件夹导入…")).Chosen() {
		s.importSkillFrom(scope, s.PickFolder)
	}
	if s.PickFiles != nil && m.Item(tx("从 .zip 导入…")).Chosen() {
		s.importSkillFrom(scope, func() (string, error) {
			paths, err := s.PickFiles()
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		})
	}
	if m.Item(tx("从分享链接安装…")).Chosen() {
		s.openSkillShare(shareTabReceive, nil)
	}
}
