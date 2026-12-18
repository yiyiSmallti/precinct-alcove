package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// pageBotImport is the add-contact page for imported (.alcovebot) and
// organisation-distributed bots waiting on the owner's confirmation.
const pageBotImport = "bot-import"

// botExportState tracks the export action on a bot's settings rail.
type botExportState struct {
	busy bool
	path string
	err  string
}

// botExport returns a bot's export state, creating it on first use.
func (s *Shell) botExport(ct app.Contact) *botExportState {
	if s.bots.exports == nil {
		s.bots.exports = map[string]*botExportState{}
	}
	key := ct.Home + "/" + ct.ID
	st := s.bots.exports[key]
	if st == nil {
		st = &botExportState{}
		s.bots.exports[key] = st
	}
	return st
}

// canExportBot reports whether ct can be packed into an .alcovebot file on
// this device: only self-made and imported bots whose home is here.
func (s *Shell) canExportBot(ct app.Contact) bool {
	if s.App == nil || s.SaveBotFile == nil {
		return false
	}
	if ct.Home != s.App.Identity.ID {
		return false
	}
	return ct.Source == bots.SourceSelf || ct.Source == bots.SourceImported
}

// botShareRail renders the 分享 section at the foot of a bot's settings rail.
func (s *Shell) botShareRail(c *ui.Context, pal *palette, ct app.Contact) {
	if !s.canExportBot(ct) {
		return
	}
	t := c.Theme()
	st := s.botExport(ct)
	ui.Box(c).Height(1).Background(pal.hairline).Margin(8, 0)
	railGroup(c, pal, tx("分享"))
	ui.Text(c, tx("导出为 .alcovebot 文件，只含设定、人设和试跑用例，不含记忆。")).
		FontSize(11.5).TextColor(pal.subtle).LineHeight(1.45)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0).Children(func() {
		if usableButton(c, btnSecondary, tx("导出并分享…"), !st.busy).Key("bot-export").Clicked() && !st.busy {
			s.exportBot(ct)
		}
		if st.busy {
			ui.Spinner(c)
		}
	})
	if st.err != "" {
		ui.Text(c, st.err).FontSize(11.5).TextColor(t.Danger).Padding(4, 0, 0)
	}
	if st.path != "" {
		ui.Column(c).Gap(4).Padding(4, 0, 0).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("已导出：%s"), filepath.Base(st.path))).
				FontSize(11.5).TextColor(t.TextMuted).Tooltip(st.path).Selectable()
			if s.Reveal != nil {
				path := st.path
				railInlineLink(c, pal, "bot-export-reveal", tx("在文件夹中显示"), func() {
					go s.Reveal(path)
				})
			}
		})
	}
}

// exportBot packs ct as an .alcovebot archive and asks where to save it.
func (s *Shell) exportBot(ct app.Contact) {
	if !s.canExportBot(ct) {
		return
	}
	st := s.botExport(ct)
	if st.busy {
		return
	}
	st.busy, st.err, st.path = true, "", ""
	id := ct.ID
	saveFile := s.SaveBotFile
	go func() {
		data, name, err := s.App.ExportBot(id)
		if err != nil {
			s.post(func() {
				st.busy = false
				st.err = fmt.Sprintf(tx("导出失败：%s"), describe(err))
			})
			return
		}
		path, err := saveFile(name)
		if err != nil {
			s.post(func() {
				st.busy = false
				st.err = fmt.Sprintf(tx("导出失败：%s"), describe(err))
			})
			return
		}
		if path == "" {
			s.post(func() { st.busy = false })
			return
		}
		if !strings.HasSuffix(strings.ToLower(path), bots.PackageExt) {
			path += bots.PackageExt
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			s.post(func() {
				st.busy = false
				st.err = fmt.Sprintf(tx("写入文件失败：%s"), describe(err))
			})
			return
		}
		s.post(func() {
			st.busy = false
			st.path = path
		})
	}()
}

// importBotFile asks the user for an .alcovebot file, stages it via App.ImportBot,
// and opens the add-contact confirmation page.
func (s *Shell) importBotFile() {
	if s.App == nil || s.PickBotFile == nil || s.bots.importing {
		return
	}
	s.bots.importing = true
	s.bots.importErr = ""
	pickFile := s.PickBotFile
	go func() {
		path, err := pickFile()
		if err != nil {
			s.post(func() {
				s.bots.importing = false
				s.notice = fmt.Sprintf(tx("选择文件失败：%s"), describe(err))
			})
			return
		}
		if path == "" {
			s.post(func() { s.bots.importing = false })
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			s.post(func() {
				s.bots.importing = false
				s.notice = fmt.Sprintf(tx("读取文件失败：%s"), describe(err))
			})
			return
		}
		pg, err := s.App.ImportBot(context.Background(), data, filepath.Base(path))
		s.post(func() {
			s.bots.importing = false
			if err != nil {
				s.bots.importErr = describe(err)
				s.notice = fmt.Sprintf(tx("导入失败：%s"), describe(err))
				return
			}
			s.bots.draftErr = ""
			s.notice = ""
			// Show the staged page immediately while loadContacts refreshes.
			replaced := false
			for i, cur := range s.bots.imports {
				if cur.Draft == pg.Draft {
					s.bots.imports[i] = pg
					replaced = true
					break
				}
			}
			if !replaced {
				s.bots.imports = append(s.bots.imports, pg)
			}
			s.page = pageBotImport
			s.loadContacts()
		})
	}()
}

// botImportView shows imported and organisation-distributed bots waiting for
// confirmation before becoming contacts.
func (s *Shell) botImportView(c *ui.Context, pal *palette) {
	t := c.Theme()
	topBar(c, pal, func() {
		pageTitle(c, tx("导入与下发的 Bot"))
		ui.Spacer(c)
		if len(s.bots.imports) > 0 && s.App != nil && s.PickBotFile != nil {
			if usableButton(c, btnSecondary, tx("导入 .alcovebot…"), !s.bots.importing).Key("import-bot-top").Clicked() && !s.bots.importing {
				s.importBotFile()
			}
		}
	})
	empty := func(state func(*ui.Context, *ui.SVG, ui.Color, string, string, func())) {
		state(c, icChat, pal.subtle, tx("没有待确认的 Bot"), tx("选择别人分享的 .alcovebot 文件，确认权限后即可加为联系人。"), func() {
			if s.App != nil && s.PickBotFile != nil {
				if usableButton(c, btnPrimary, tx("选择 .alcovebot 文件…"), !s.bots.importing).Clicked() && !s.bots.importing {
					s.importBotFile()
				}
			}
		})
	}
	if len(s.bots.imports) == 0 && s.bots.importOrgProblem == "" && s.bots.importErr == "" {
		empty(emptyPage)
		return
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(24, 32, 32).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(colW).MaxWidthPercent(100).Gap(16).Children(func() {
				if s.bots.importOrgProblem != "" {
					ui.Text(c, fmt.Sprintf(tx("组织下发的 Bot 暂不可用：%s"), s.bots.importOrgProblem)).
						FontSize(12.5).TextColor(pal.waiting)
				}
				if s.bots.importErr != "" {
					ui.Text(c, fmt.Sprintf(tx("上次导入失败：%s"), s.bots.importErr)).
						FontSize(12.5).TextColor(t.Danger)
				}
				if len(s.bots.imports) == 0 {
					empty(emptyState)
					return
				}
				for _, pg := range s.bots.imports {
					s.botConfirmCard(c, pal, pg, true)
				}
			})
		})
	})
}

// confirmImport adds an imported or organisation-distributed bot as a contact.
func (s *Shell) confirmImport(pg bots.Page, ticks map[string]bool) {
	s.bots.confirming, s.bots.draftErr = pg.Draft, ""
	picked := map[string]bool{}
	for k, v := range ticks {
		picked[k] = v
	}
	go func() {
		b, err := s.App.ConfirmBotImport(context.Background(), pg.Draft, pg.Stamp, picked)
		s.post(func() {
			s.bots.confirming = ""
			if err != nil {
				s.bots.draftErr = tx(err.Error())
			} else {
				delete(s.bots.ticks, pg.Draft)
				s.bots.imports = removeImportPage(s.bots.imports, pg.Draft)
				if len(s.bots.imports) == 0 {
					contactID := b.ID
					if b.Source == bots.SourceOrg {
						contactID = "org:" + b.ID
					}
					s.openBot(app.Contact{Home: b.Home, ID: contactID})
				}
			}
			s.loadContacts()
		})
	}()
}

// declineImport turns an imported or organisation-distributed bot down.
func (s *Shell) declineImport(pg bots.Page) {
	s.bots.confirming, s.bots.draftErr = pg.Draft, ""
	go func() {
		err := s.App.DeclineBotImport(pg.Draft)
		s.post(func() {
			s.bots.confirming = ""
			if err != nil {
				s.bots.draftErr = tx(err.Error())
			} else {
				delete(s.bots.ticks, pg.Draft)
				s.bots.imports = removeImportPage(s.bots.imports, pg.Draft)
			}
			s.loadContacts()
		})
	}()
}

func removeImportPage(list []bots.Page, draft string) []bots.Page {
	var out []bots.Page
	for _, pg := range list {
		if pg.Draft != draft {
			out = append(out, pg)
		}
	}
	return out
}

// botImportHeading returns the eyebrow label for an add-contact confirmation card.
func botImportHeading(pg bots.Page, imported bool) string {
	if !imported {
		return tx("加为联系人？")
	}
	if pg.Source == bots.SourceOrg {
		return tx("组织下发 · 加为联系人？")
	}
	if pg.Origin != "" {
		return fmt.Sprintf(tx("来自 %s · 加为联系人？"), pg.Origin)
	}
	return tx("导入 Bot · 加为联系人？")
}
