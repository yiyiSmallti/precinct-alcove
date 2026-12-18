package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

const maxFormPDF = 64 << 20

// pdfFormState is the form of a previewed PDF. The viewer shows the file;
// the fields are filled in here, and the filled form saved as a new file.
type pdfFormState struct {
	size, mod int64 // the file the fields are of
	reading   bool
	cancel    func()
	err       error
	fields    []editorx.PDFField

	open bool
	// What each field is now: the text or the choice, a check box's "on"
	// state or PDFOff, and the choices of a list of several.
	vals  []string
	picks [][]string

	saving bool
	note   string // what saving did
	saved  string // the file saved to
}

func (p *pdfFormState) end() {
	if p.cancel != nil {
		p.cancel()
		p.cancel, p.reading = nil, false
	}
}

// reset puts every field back to the file's value.
func (p *pdfFormState) reset() {
	p.vals, p.picks = make([]string, len(p.fields)), make([][]string, len(p.fields))
	for i, f := range p.fields {
		p.vals[i] = f.Value
		p.picks[i] = slices.Clone(f.Values)
	}
}

// changes are the fields that are not what the file has.
func (p *pdfFormState) changes() map[string][]string {
	out := map[string][]string{}
	for i, f := range p.fields {
		if f.ReadOnly || i >= len(p.vals) {
			continue
		}
		if f.MultiSelect {
			if picks := p.picks[i]; !slices.Equal(picks, f.Values) && (len(picks) > 0 || len(f.Values) > 0) {
				out[f.Name] = slices.Clone(picks)
			}
			continue
		}
		if v := p.vals[i]; v != f.Value {
			out[f.Name] = []string{v}
		}
	}
	return out
}

// readPDFForm reads the fields, once for each version of the file.
func (s *Shell) readPDFForm(fp *filePreviewState) {
	if fp.pdfForm == nil {
		fp.pdfForm = &pdfFormState{}
	}
	p := fp.pdfForm
	// Every PDF previewed is looked at: a big one is no form anyone fills.
	if p.reading || p.size == fp.meta.Size && p.mod == fp.meta.ModTime.UnixNano() || fp.meta.Size > maxFormPDF {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.reading, p.cancel = true, cancel
	p.size, p.mod = fp.meta.Size, fp.meta.ModTime.UnixNano()
	path, pin := fp.path, fp.pin
	var fields []editorx.PDFField
	var err error
	s.aside(func() {
		if pin != nil {
			if _, err = pin.stat(); err != nil {
				return
			}
		}
		fields, err = editorx.ReadPDFForm(ctx, path)
	}, func() {
		stopped := ctx.Err() != nil
		cancel()
		if stopped {
			return
		}
		p.reading, p.cancel, p.err, p.fields = false, nil, err, fields
		p.reset()
		if len(fields) == 0 {
			p.open = false
		}
	})
}

// savePDFForm asks where to save the filled form and writes it there.
func (s *Shell) savePDFForm(fp *filePreviewState) {
	p := fp.pdfForm
	if s.SaveFile == nil || p.saving {
		return
	}
	values := p.changes()
	src := fp.path
	name := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)) + tx("-已填写") + ".pdf"
	p.saving, p.note, p.saved = true, "", ""
	go func() {
		dst, err := s.SaveFile(name)
		if err == nil && dst != "" {
			err = editorx.FillPDFForm(context.Background(), src, dst, values)
		}
		s.post(func() {
			p.saving = false
			switch {
			case err != nil:
				p.note = fmt.Sprintf(tx("保存失败：%s"), describe(err))
			case dst != "":
				p.note, p.saved = fmt.Sprintf(tx("已另存为 %s"), dst), dst
			}
		})
	}()
}

// pdfFormBar says a PDF has a form, and has its fields filled in.
func (s *Shell) pdfFormBar(c *ui.Context, pal *palette, v *wsView, fp *filePreviewState) {
	if fp.meta.Kind != filepreview.KindPDF {
		return
	}
	s.readPDFForm(fp)
	p := fp.pdfForm
	t := c.Theme()
	if errors.Is(p.err, editorx.ErrPDFXFA) {
		ui.Row(c).Key("pdf-form-xfa").Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(pal.waitFill).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icAlert).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, tx("这是 XFA 表单（Adobe LiveCycle 做的动态表单），Alcove 读不了也填不了，请用 Adobe Acrobat 打开填写")).FontSize(12).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		})
		return
	}
	if len(p.fields) == 0 {
		return
	}
	ui.Column(c).Key("pdf-form").Shrink(0).Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icPencil).Size(14, 14).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, fmt.Sprintf(tx("这份 PDF 有 %d 个表单字段"), len(p.fields))).FontSize(12).TextColor(t.TextMuted).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			label := tx("填写表单")
			if p.open {
				label = tx("收起")
			}
			if smallButton(c, btnSecondary, label).Clicked() {
				p.open = !p.open
			}
		})
		if !p.open {
			return
		}
		ui.Scroll(c).Key("pdf-form-fields").Height(300).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			ui.Column(c).Padding(8, 12).Gap(12).Children(func() {
				for i := range p.fields {
					s.pdfFormField(c.Key(fmt.Sprintf("pdf-field-%d", i)), pal, p, i)
				}
			})
		})
		changed := len(p.changes())
		ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			note := p.note
			if note == "" && changed > 0 {
				note = fmt.Sprintf(tx("改了 %d 个字段"), changed)
			}
			ui.Text(c, note).FontSize(11.5).TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(note)
			if p.saved != "" && smallButton(c, btnGhost, tx("打开")).Clicked() {
				s.openFile(v.ws.ID, p.saved, nil, 0)
			}
			if smallUsableButton(c, btnGhost, tx("还原"), changed > 0 && !p.saving).Clicked() {
				p.reset()
				p.note, p.saved = "", ""
			}
			if s.SaveFile != nil {
				label := tx("另存为…")
				if p.saving {
					label = tx("正在保存…")
				}
				if smallUsableButton(c, btnPrimary, label, changed > 0 && !p.saving).
					Tooltip(tx("把填好的表单存成一个新的 PDF，原文件不变")).Clicked() {
					s.savePDFForm(fp)
				}
			}
		})
	})
}

// pdfFormField is one field and what fills it in.
func (s *Shell) pdfFormField(c *ui.Context, pal *palette, p *pdfFormState, i int) {
	t := c.Theme()
	f := p.fields[i]
	label := f.Label
	if label == "" {
		label = f.Name
	}
	if f.Required {
		label += " *"
	}
	usable := !f.ReadOnly && !p.saving
	ui.Column(c).Gap(4).Children(func() {
		if f.Kind != editorx.PDFFieldCheckbox {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(12).FontWeight(600).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(f.Name)
				if f.Page > 0 {
					ui.Text(c, fmt.Sprintf(tx("第 %d 页"), f.Page)).FontSize(11).TextColor(pal.subtle).Shrink(0)
				}
			})
		}
		// A field that cannot be changed is shown from a copy.
		val := &p.vals[i]
		if !usable {
			kept := *val
			val = &kept
		}
		switch f.Kind {
		case editorx.PDFFieldText:
			if f.Multiline {
				areaField(c, pal, val, btnS, usable)
			} else {
				textField(c, pal, val, btnS, usable)
			}
		case editorx.PDFFieldCheckbox:
			on := *val != "" && *val != editorx.PDFOff
			box := ui.Checkbox(c, &on, label).FontSize(12).Tooltip(f.Name)
			if !usable {
				box.Disabled(true)
			}
			switch {
			case !on:
				*val = editorx.PDFOff
			case len(f.Options) > 0 && (*val == "" || *val == editorx.PDFOff):
				*val = f.Options[0].Value
			}
		case editorx.PDFFieldRadio:
			ui.RadioGroup(c, func() {
				for _, o := range f.Options {
					r := ui.Radio(c, val, o.Value, o.Shown())
					if !usable {
						r.Disabled(true)
					}
				}
			}).Label(label)
			if usable && *val != editorx.PDFOff {
				ui.Row(c).Children(func() {
					if smallButton(c, btnGhost, tx("清除选择")).Clicked() {
						*val = editorx.PDFOff
					}
				})
			}
		case editorx.PDFFieldCombo, editorx.PDFFieldList:
			if f.MultiSelect {
				picks := p.picks[i]
				for _, o := range f.Options {
					on := slices.Contains(picks, o.Value)
					box := ui.Checkbox(c, &on, o.Shown()).FontSize(12)
					if !usable {
						box.Disabled(true)
					}
					if on != slices.Contains(picks, o.Value) {
						if on {
							picks = append(picks, o.Value)
						} else {
							picks = slices.DeleteFunc(slices.Clone(picks), func(v string) bool { return v == o.Value })
						}
					}
				}
				// Kept in the form's order.
				slices.SortFunc(picks, func(a, b string) int {
					return slices.IndexFunc(f.Options, func(o editorx.PDFOption) bool { return o.Value == a }) -
						slices.IndexFunc(f.Options, func(o editorx.PDFOption) bool { return o.Value == b })
				})
				if usable {
					p.picks[i] = picks
				}
				break
			}
			shown := []string{tx("（不选）")}
			for _, o := range f.Options {
				shown = append(shown, o.Shown())
			}
			cur := shown[0]
			if k := slices.IndexFunc(f.Options, func(o editorx.PDFOption) bool { return o.Value == *val }); k >= 0 {
				cur = shown[k+1]
			} else if *val != "" {
				shown = append(shown, *val) // text of its own, in a drop-down that takes it
				cur = *val
			}
			if f.Editable && usable {
				textField(c, pal, val, btnS, true).Placeholder(tx("可以直接输入，或从下面选"))
			}
			sel := ui.Select(c, &cur, shown).MaxWidthPercent(100)
			if !usable {
				sel.Disabled(true)
			}
			if sel.Changed() {
				*val = ""
				if k := slices.Index(shown, cur); k > 0 && k <= len(f.Options) {
					*val = f.Options[k-1].Value
				} else if k > len(f.Options) {
					*val = cur
				}
			}
		case editorx.PDFFieldSignature:
			ui.Text(c, tx("签名字段，这里不能填写")).FontSize(12).TextColor(t.TextMuted)
		}
	})
}
