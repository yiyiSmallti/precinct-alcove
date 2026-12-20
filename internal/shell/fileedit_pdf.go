package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// pdfFindState is the search in a PDF. The page that shows it is the
// system's own viewer, which a script cannot search: Alcove reads the text
// itself, lists where the words are, and sends the viewer to the page.
type pdfFindState struct {
	open      bool
	autofocus bool
	query     string
	matchCase bool

	text    *editorx.PDFText
	size    int64 // the file the text is of
	mod     int64
	reading bool
	err     string
	cancel  func()

	asked     pdfAsk // what matches answers
	searching bool
	matches   []editorx.PDFMatch
	cur       int
	jumps     int
	list      ui.ListState
}

type pdfAsk struct {
	query     string
	matchCase bool
	text      *editorx.PDFText
}

func (p *pdfFindState) end() {
	p.open, p.text, p.matches, p.asked = false, nil, nil, pdfAsk{}
	if p.cancel != nil {
		p.cancel()
		p.cancel, p.reading = nil, false
	}
}

func (fp *filePreviewState) togglePDFFind() {
	if fp.pdfFind != nil && fp.pdfFind.open {
		fp.pdfFind.end()
		return
	}
	if fp.pdfFind == nil {
		fp.pdfFind = &pdfFindState{}
	}
	fp.pdfFind.open, fp.pdfFind.autofocus = true, true
}

// readPDF reads the file's text, once for each version of it.
func (s *Shell) readPDF(fp *filePreviewState) {
	p := fp.pdfFind
	if p.reading || p.size == fp.meta.Size && p.mod == fp.meta.ModTime.UnixNano() && (p.text != nil || p.err != "") {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.reading, p.err, p.text, p.cancel = true, "", nil, cancel
	p.size, p.mod = fp.meta.Size, fp.meta.ModTime.UnixNano()
	path, pin := fp.path, fp.pin
	var text *editorx.PDFText
	var err error
	s.aside(func() {
		if pin != nil {
			if _, err = pin.stat(); err != nil {
				return
			}
		}
		text, err = editorx.ReadPDFText(ctx, path)
	}, func() {
		stopped := ctx.Err() != nil
		cancel()
		if stopped {
			return
		}
		p.reading, p.cancel, p.text = false, nil, text
		if err != nil {
			p.err = describe(err)
		}
	})
}

// searchPDF searches again when the words asked for changed, one search at a
// time.
func (s *Shell) searchPDF(v *wsView, fp *filePreviewState) {
	p := fp.pdfFind
	ask := pdfAsk{strings.TrimSpace(p.query), p.matchCase, p.text}
	if p.text == nil || p.searching || ask == p.asked {
		return
	}
	p.searching = true
	var found []editorx.PDFMatch
	s.aside(func() { found = ask.text.Search(ask.query, ask.matchCase) }, func() {
		p.searching = false
		if !p.open {
			return
		}
		p.asked, p.matches, p.cur = ask, found, 0
		if len(found) > 0 {
			s.goToPDFMatch(v, fp, 0)
		}
	})
}

// goToPDFMatch shows the page of match i.
func (s *Shell) goToPDFMatch(v *wsView, fp *filePreviewState, i int) {
	p := fp.pdfFind
	if len(p.matches) == 0 {
		return
	}
	from := p.matches[p.cur].Page
	p.cur = (i + len(p.matches)) % len(p.matches)
	p.list.ScrollIntoView(p.cur)
	page := p.matches[p.cur].Page
	if fp.url == "" || p.jumps > 0 && from == page {
		return // the viewer is there, and may be scrolled in it
	}
	p.jumps++
	// A viewer reads the page of an address as it loads: another address
	// each time has it load.
	base, _, _ := strings.Cut(fp.url, "#")
	base, _, _ = strings.Cut(base, "&find=")
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	fp.url = fmt.Sprintf("%s%sfind=%d#page=%d", base, sep, p.jumps, page)
}

// pdfFindBar is the search over a PDF's preview.
func (s *Shell) pdfFindBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState) {
	if fp.meta.Kind != filepreview.KindPDF {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyF) {
		if fp.pdfFind == nil || !fp.pdfFind.open {
			fp.togglePDFFind()
		}
		fp.pdfFind.autofocus = true
	}
	p := fp.pdfFind
	if p == nil || !p.open {
		return
	}
	s.readPDF(fp)
	s.searchPDF(v, fp)
	t := c.Theme()
	ui.Column(c).Key("pdf-find-wrap").Shrink(0).Background(pal.card).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			in := textField(c.Key("pdf-find-input"), pal, &p.query, btnS, true).
				Grow(1).MinWidth(0).Placeholder(tx("在 PDF 中查找…"))
			if p.autofocus {
				in.Focus()
				p.autofocus = false
			}
			if in.Submitted() {
				s.goToPDFMatch(v, fp, p.cur+1)
			}
			if in.Shortcut(ui.Shift, ui.KeyEnter) {
				s.goToPDFMatch(v, fp, p.cur-1)
			}
			if smallIconButton(c, pal, icClose, tx("关闭查找")).Clicked() {
				p.end()
			}
		})
		// On a line of its own: the column is narrow.
		ui.Row(c).Padding(0, 12, 8, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			level := btnGhost
			if p.matchCase {
				level = btnSecondary
			}
			if smallButton(c, level, "Aa").Tooltip(tx("区分大小写")).Clicked() {
				p.matchCase = !p.matchCase
			}
			label := ""
			switch {
			case p.reading:
				label = tx("正在读取…")
			case p.err != "" || strings.TrimSpace(p.query) == "":
			case len(p.matches) > 0:
				label = fmt.Sprintf("%d/%d", p.cur+1, len(p.matches))
			default:
				label = tx("没有找到")
			}
			ui.Text(c, label).FontSize(11.5).TextColor(t.TextMuted).Grow(1).MinWidth(0).Padding(0, 4)
			some := len(p.matches) > 0
			if smallUsableButton(c, btnGhost, tx("上一个"), some).Tooltip(tx("上一处（Shift+Enter）")).Clicked() {
				s.goToPDFMatch(v, fp, p.cur-1)
			}
			if smallUsableButton(c, btnGhost, tx("下一个"), some).Tooltip(tx("下一处（Enter）")).Clicked() {
				s.goToPDFMatch(v, fp, p.cur+1)
			}
		})
		note := p.err
		if p.text != nil && p.text.Blank > 0 {
			note = fmt.Sprintf(tx("%d 页里有 %d 页没有能读出来的文字（多半是扫描的图片），不在查找范围里"), p.text.Pages(), p.text.Blank)
		}
		if note != "" {
			ui.Text(c, note).FontSize(12).TextColor(t.TextMuted).Padding(0, 12, 8, 12)
		}
		if len(p.matches) == 0 {
			return
		}
		ui.List(c, &p.list, len(p.matches), func(i int) {
			m := p.matches[i]
			row := ui.Row(c).Padding(4, 8).Gap(8).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable()
			if i == p.cur {
				row.Background(pal.selected)
			} else if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				ui.Text(c, fmt.Sprintf(tx("第 %d 页"), m.Page)).FontSize(11.5).FontWeight(600).TextColor(pal.link).Shrink(0)
				ui.Text(c, m.Snippet).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			if row.Clicked() {
				s.goToPDFMatch(v, fp, i)
			}
		}).Height(132).Padding(4, 8).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline)
	})
}
