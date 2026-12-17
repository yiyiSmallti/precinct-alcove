package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

type pdfFindState struct {
	open      bool
	autofocus bool
	query     string
	lastQuery string
	matchCase bool
	lastCase  bool

	webMatches int
	webActive  int

	seq        uint64
	searching  bool
	searchErr  string
	docMatches []editorx.PDFMatch
	docActive  int
}

func (s *Shell) togglePDFFind(v *wsView, fp *filePreviewState) {
	if fp == nil || fp.meta.Kind != filepreview.KindPDF {
		return
	}
	if fp.pdfFind == nil {
		fp.pdfFind = &pdfFindState{}
	}
	if fp.pdfFind.open {
		s.closePDFFind(v, fp)
		return
	}
	fp.pdfFind.open = true
	fp.pdfFind.autofocus = true
}

func (s *Shell) closePDFFind(v *wsView, fp *filePreviewState) {
	if fp == nil || fp.pdfFind == nil {
		return
	}
	fp.pdfFind.open = false
	fp.pdfFind.webMatches = 0
	fp.pdfFind.webActive = 0
	if view := s.previewViews[v.ws.ID]; view != nil {
		go view.Page().StopFindInPage()
	}
}

func (s *Shell) runPDFFind(v *wsView, fp *filePreviewState, backward, findNext bool) {
	pf := fp.pdfFind
	if pf == nil {
		return
	}
	q := strings.TrimSpace(pf.query)
	if q == "" {
		pf.webMatches, pf.webActive = 0, 0
		pf.docMatches, pf.docActive = nil, 0
		pf.searching, pf.searchErr = false, ""
		if view := s.previewViews[v.ws.ID]; view != nil {
			go view.Page().StopFindInPage()
		}
		return
	}

	wsID := v.ws.ID
	path := fp.path
	matchCase := pf.matchCase
	view := s.previewViews[wsID]

	// 1. Drive native WebView FindInPage when a WebView exists.
	if view != nil {
		opts := mygo.FindOptions{
			MatchCase: matchCase,
			Backward:  backward,
			FindNext:  findNext,
		}
		go func() {
			res, err := view.Page().FindInPage(q, opts)
			if err != nil {
				return
			}
			s.post(func() {
				curV := s.view(wsID)
				if curV == nil {
					return
				}
				curFP := s.previewOf(curV)
				if curFP == nil || curFP.path != path || curFP.pdfFind != pf || !pf.open {
					return
				}
				pf.webMatches = res.Matches
				pf.webActive = res.Active
			})
		}()
	}

	// 2. Also index text matches in pure Go so page numbers & snippets are
	// shown immediately and work even without WebView FindInPage support.
	if !findNext || pf.lastQuery != q || pf.lastCase != matchCase {
		pf.lastQuery = q
		pf.lastCase = matchCase
		pf.seq++
		seq := pf.seq
		pf.searching = true
		pf.searchErr = ""
		go func() {
			matches, err := editorx.SearchPDF(path, q, matchCase)
			s.post(func() {
				curV := s.view(wsID)
				if curV == nil {
					return
				}
				curFP := s.previewOf(curV)
				if curFP == nil || curFP.path != path || curFP.pdfFind != pf || pf.seq != seq {
					return
				}
				pf.searching = false
				if err != nil {
					pf.searchErr = err.Error()
					pf.docMatches = nil
					pf.docActive = 0
					return
				}
				pf.docMatches = matches
				if len(matches) > 0 {
					pf.docActive = 1
				} else {
					pf.docActive = 0
				}
			})
		}()
	} else if len(pf.docMatches) > 0 {
		if backward {
			pf.docActive--
			if pf.docActive < 1 {
				pf.docActive = len(pf.docMatches)
			}
		} else {
			pf.docActive++
			if pf.docActive > len(pf.docMatches) {
				pf.docActive = 1
			}
		}
	}
}

// pdfFindBar renders the PDF text search bar and matched page snippets below
// the PDF preview header.
func (s *Shell) pdfFindBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState) {
	if fp == nil || fp.meta.Kind != filepreview.KindPDF {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyF) {
		if fp.pdfFind == nil {
			fp.pdfFind = &pdfFindState{}
		}
		fp.pdfFind.open = true
		fp.pdfFind.autofocus = true
	}
	pf := fp.pdfFind
	if pf == nil || !pf.open {
		return
	}
	t := c.Theme()

	ui.Column(c).Key("pdf-find-wrap").Shrink(0).Background(pal.card).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			in := textField(c, pal, &pf.query, btnS, true).Key("pdf-find-input").
				Grow(1).MinWidth(0).Placeholder("在 PDF 中查找文本…")
			if pf.autofocus {
				in.AutoFocus()
				pf.autofocus = false
			}
			if in.Changed() {
				s.runPDFFind(v, fp, false, false)
			}
			if in.Submitted() {
				s.runPDFFind(v, fp, false, true)
			}

			caseLvl := btnGhost
			if pf.matchCase {
				caseLvl = btnSecondary
			}
			if smallButton(c, caseLvl, "Aa").Tooltip("区分大小写").Clicked() {
				pf.matchCase = !pf.matchCase
				s.runPDFFind(v, fp, false, false)
			}

			total, active := pf.webMatches, pf.webActive
			if total == 0 && len(pf.docMatches) > 0 {
				total, active = len(pf.docMatches), pf.docActive
			}
			if strings.TrimSpace(pf.query) != "" {
				label := "无匹配"
				if pf.searching && total == 0 {
					label = "查找中…"
				} else if total > 0 {
					label = fmt.Sprintf("%d/%d", active, total)
				}
				ui.Text(c, label).FontSize(11.5).TextColor(t.TextMuted).Shrink(0)
			}

			if smallButton(c, btnGhost, "上一个").Clicked() {
				s.runPDFFind(v, fp, true, true)
			}
			if smallButton(c, btnGhost, "下一个").Clicked() {
				s.runPDFFind(v, fp, false, true)
			}
			if smallIconButton(c, pal, icClose, "关闭查找").Clicked() {
				s.closePDFFind(v, fp)
			}
		})

		if len(pf.docMatches) > 0 {
			maxShow := min(len(pf.docMatches), 50)
			ui.Scroll(c).Key("pdf-find-results").MaxHeight(132).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
				ui.Column(c).Padding(4, 8).Gap(2).Children(func() {
					for i := 0; i < maxShow; i++ {
						m := pf.docMatches[i]
						isActive := pf.docActive == i+1
						row := ui.Row(c).Key(fmt.Sprintf("pdf-m:%d:%d", m.Page, i)).
							Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable()
						if isActive {
							row.Background(pal.selected)
						} else if row.Hovered() {
							row.Background(pal.hover)
						}
						row.Children(func() {
							ui.Text(c, fmt.Sprintf("第 %d 页", m.Page)).FontSize(11.5).FontWeight(600).TextColor(pal.link).Shrink(0)
							ui.Text(c, m.Snippet).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if row.Clicked() {
							pf.docActive = i + 1
							if view := s.previewViews[v.ws.ID]; view != nil && strings.TrimSpace(pf.query) != "" {
								go func(q string, mc bool) {
									_, _ = view.Page().FindInPage(q, mygo.FindOptions{MatchCase: mc, FindNext: true})
								}(strings.TrimSpace(pf.query), pf.matchCase)
							}
						}
					}
				})
			})
		}
	})
}
