package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

// Use one variable-height virtual list for all sections. Its horizontal
// scroll drives both code columns, leaving gutters and file headers fixed.
func (s *Shell) diffList(c *ui.Context, pal *palette, d *diffState, v *diffBrowser) {
	rows := v.rows
	v.list.Header = func(i int) bool { return rows[i].kind == diffHeader }
	v.list.Selection = &v.chosen
	v.list.DragSelect = true
	colors := diffColorsOf(c.Theme(), pal)
	syntax := editor.DefaultTheme(c.Theme())
	list := ui.List(c, &v.list, len(rows)).Grow(1).Basis(0).MinWidth(0).Background(pal.code).TrackScroll(&v.scroll)
	width := list.Bounds().W
	if !v.prefs.Wrap {
		minW := v.width
		if v.prefs.Split {
			minW += width / 2
		}
		list.RowWidth(minW)
	}
	list.ItemKey(func(i int) any { return rows[i] }).Rows(func(r ui.ListRow) {
		c, row := r.Context, rows[r.Index]
		part := &v.parts[row.file]
		f := v.index.Files[row.file]
		box := ui.Row(c).AlignItems(ui.Stretch)
		if width > 0 {
			box.Width(width).Shrink(0).Translate(v.scroll.X, 0)
		}
		if row.kind == diffHeader {
			box.Background(pal.content)
		}
		if row.kind == diffChange && row == v.current {
			box.Background(pal.selected)
		}
		box.Children(func() {
			switch row.kind {
			case diffHeader:
				ui.Row(c).Height(34).Padding(0, 8).Gap(4).Grow(1).MinWidth(0).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					label := tx("收起")
					if part.collapsed {
						label = tx("展开")
					}
					if smallButton(c, btnGhost, label).Clicked() {
						part.collapsed = !part.collapsed
						v.dirty = true
					}
					fileTypeIcon(c, pal, f.Path, 12)
					tag(c, pal, tx(diffStatusLabels[f.Status]))
					ui.Text(c, diffFileTitle(f)).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).FontSize(12.5).FontWeight(600).Tooltip(diffFileTitle(f))
					changeStat(c, pal, pal.content, f.Added, f.Removed)
					label = tx("未看")
					if part.viewed {
						label = tx("已看")
					}
					if smallButton(c, btnGhost, label).Tooltip(tx("切换已看标记")).Clicked() {
						part.viewed = !part.viewed
						part.manual = true
					}
					if d.ws != "" && s.OpenPath != nil && f.Status != "deleted" && smallButton(c, btnGhost, tx("打开")).Clicked() {
						v.openErr = ""
						go func() {
							path, err := v.index.OpenPath(row.file)
							if err == nil {
								err = s.openViewerFile(d.ws, v.index.Root(), path)
							}
							if err != nil {
								s.post(func() {
									if s.diff == d && d.browser == v {
										v.openErr = tx("无法打开文件：") + err.Error()
									}
								})
							}
						}()
					}
				})
			case diffInfo:
				data := part.data
				switch {
				case part.loading:
					ui.Spinner(c).Size(14, 14).Margin(8)
				case data == nil:
					if v.deferred(row.file) {
						if smallButton(c, btnSecondary, fmt.Sprintf(tx("加载大文件（%d 行改动）"), f.Added+f.Removed)).Margin(8).Clicked() {
							s.loadDiffPart(d, v, row.file, true)
						}
					} else {
						ui.Text(c, tx("正在加载…")).Padding(8).FontSize(12).TextColor(pal.subtle)
					}
				case data.err != "":
					ui.Text(c, data.err).TextColor(c.Theme().Danger).FontSize(12).Padding(8).MinWidth(0).Shrink(1)
					if !data.limited && smallButton(c, btnGhost, tx("重试")).Clicked() {
						s.loadDiffPart(d, v, row.file, true)
					}
				case data.picture:
					diffPictures(c, pal, data, v.prefs.Split)
				case data.binary:
					ui.Text(c, tx("二进制文件")).Padding(8).FontSize(12).TextColor(pal.subtle)
				default:
					ui.Text(c, tx("没有可显示的文本改动")).Padding(8).FontSize(12).TextColor(pal.subtle)
				}
			case diffHidden:
				if smallButton(c, btnGhost, fmt.Sprintf(tx("展开 %d 行未改动内容"), row.pair)).Clicked() {
					if part.open == nil {
						part.open = map[int]bool{}
					}
					part.open[row.a] = true
					v.selectionErr = ""
					v.dirty = true
				}
			default:
				p := part.data
				a, b := row.a, row.b
				if a == 0 {
					a = row.pair
				}
				if b == 0 {
					b = row.pair
				}
				var left, right []linediff.Span
				if row.kind == diffChange && a > 0 && b > 0 {
					x, y := p.old.lines[a-1], p.cur.lines[b-1]
					if len(x) <= diffLineBytes && len(y) <= diffLineBytes {
						left, right = linediff.Characters(x, y)
					}
				}
				num := diffNumW(max(len(p.old.lines), len(p.cur.lines)))
				cell := func(old bool) {
					n, source, spans := row.b, &p.cur, right
					if old {
						n, source, spans = row.a, &p.old, left
					}
					pane := ui.Row(c).Basis(0).Grow(1).MinWidth(0).MinHeight(diffRowH).AlignItems(ui.Start)
					if v.prefs.Split && old {
						pane.BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline)
					}
					if n == 0 {
						return
					}
					ink, bg, word, sign := colors.same, ui.Transparent, ui.Transparent, " "
					if row.kind == diffChange {
						if old {
							ink, bg, word, sign = colors.delInk, colors.delBg, colors.delWord, "−"
						} else {
							ink, bg, word, sign = colors.addInk, colors.addBg, colors.addWord, "+"
						}
					}
					if d.selFile == f.Path && n >= d.selFrom && n <= d.selTo && (old == d.selOld || !v.prefs.Split && row.kind == diffContext) {
						bg = c.Theme().Accent.Alpha(0.2)
					} else if commented(d, f.Path, n) {
						bg = pal.waiting.Alpha(0.14)
					}
					pane.Background(bg).Children(func() {
						if !v.prefs.Split {
							diffNum(c, pal, row.a, num)
							diffNum(c, pal, row.b, num)
						} else {
							diffNum(c, pal, n, num)
						}
						ui.Text(c, sign).FontSize(diffFont).Font(pal.mono).TextColor(ink).Width(diffSignW + 4).TextAlign(ui.Center).Shrink(0)
						code := ui.Row(c).Grow(1).Basis(0).MinWidth(0).Clip()
						if !v.prefs.Wrap {
							code.ScrollWith(list)
						}
						code.Children(func() {
							parts := diffSyntax(source, n, spans, ink, word, pal.mono, syntax)
							if len(parts) == 0 {
								return
							}
							text := ui.RichText(c, parts...).LineHeight(diffLead)
							if v.prefs.Wrap {
								text.MinWidth(0).Grow(1)
							} else {
								text.NoWrap().Shrink(0)
							}
						})
					})
				}
				if v.prefs.Split {
					cell(true)
					cell(false)
				} else {
					cell(row.b == 0)
				}
			}
		})
	})
	if list.Changed() {
		x, _, _ := list.PointerPosition()
		old := v.prefs.Split && x < width/2
		if v.list.DragSelecting() {
			old = d.selOld
		}
		v.selectLines(d, old)
	}
	// MyGo keys selections by row. Consume the gesture here so a second
	// press on the same row (including its other side) also emits Changed.
	if !v.list.DragSelecting() {
		v.chosen.Clear()
	}
}

// Intersect syntax tokens with the character edit runs, both byte-based.
func diffSyntax(src *diffSource, n int, edits []linediff.Span, ink, word ui.Color, font string, theme *editor.Theme) []ui.Span {
	line := diffDisplayLine(src.lines[n-1])
	var tokens []editor.Token
	if src.lexer != nil && len(src.lines[n-1]) <= diffLineBytes {
		tokens, _ = src.lexer.Tokenize(line, src.states[n-1], nil)
	}
	var out []ui.Span
	offset, end := 0, 0
	changed := false
	for offset < len(line) {
		for end <= offset && len(edits) > 0 {
			end += len(edits[0].Text)
			changed = edits[0].Changed
			edits = edits[1:]
		}
		for len(tokens) > 0 && tokens[0].End <= offset {
			tokens = tokens[1:]
		}
		to, color := len(line), ink
		if len(tokens) > 0 {
			to = min(to, tokens[0].End)
			if tokens[0].Kind != editor.TokenText {
				color = theme.TokenColor(tokens[0].Kind)
			}
		}
		if end > offset {
			to = min(to, end)
		}
		span := ui.Span{Text: strings.ReplaceAll(line[offset:to], "\t", "    "), Font: font, Size: diffFont, Color: color}
		if changed {
			span.Background = word
			span.Radius = 2
		}
		out = append(out, span)
		offset = to
	}
	return out
}

func diffPictures(c *ui.Context, pal *palette, data *diffContent, split bool) {
	var box ui.Element
	if split {
		box = ui.Row(c)
	} else {
		box = ui.Column(c)
	}
	box.Grow(1).MinWidth(0).Gap(8).Padding(8).Children(func() {
		for i, img := range data.pictures {
			pane := ui.Column(c).MinWidth(0).Gap(4)
			if split {
				pane.Basis(0).Grow(1)
			}
			pane.Children(func() {
				title := []string{"改动前", "改动后"}[i]
				if img == nil {
					ui.Text(c, fmt.Sprintf(tx("%s · 无预览"), tx(title))).FontSize(12).TextColor(pal.subtle)
					return
				}
				w, h := img.Size()
				ui.Text(c, fmt.Sprintf("%s · %d × %d", title, w, h)).FontSize(12).TextColor(pal.subtle)
				ui.Image(c, img).Fit(ui.Contain).FillWidth().Height(min(420, float32(h))).Label(title)
			})
		}
	})
}
