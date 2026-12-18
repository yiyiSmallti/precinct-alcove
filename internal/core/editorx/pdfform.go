package editorx

// PDF forms (AcroForm): what fields a form has, and the form filled in. The
// values are written as an incremental update after the file's own bytes,
// which stay as they were: the objects that change are written again, with
// a cross-reference section that points to them. XFA forms, which describe
// themselves in XML a viewer lays out, are refused.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

var (
	ErrPDFXFA    = errors.New("这是 XFA 表单（Adobe LiveCycle 做的动态表单），Alcove 读不了也填不了，请用 Adobe Acrobat 打开填写")
	ErrPDFLocked = errors.New("PDF 有密码保护，读不了表单")
	ErrPDFNoForm = errors.New("这份 PDF 没有可以填写的表单字段")
	errPDFBroken = errors.New("PDF 损坏，读不了表单")
	errPDFXref   = errors.New("PDF 的交叉引用表损坏，没法写入填好的表单")
)

// The kinds of field.
const (
	PDFFieldText      = "text"
	PDFFieldCheckbox  = "checkbox"
	PDFFieldRadio     = "radio"
	PDFFieldCombo     = "combo" // a drop-down
	PDFFieldList      = "list"
	PDFFieldSignature = "signature"
)

// PDFOff is the value of a check box or of radio buttons none of which is on.
const PDFOff = "Off"

// PDFOption is one of the values a field may take.
type PDFOption struct {
	Value string `json:"value"`
	// Label is what the form shows for it, when not the value.
	Label string `json:"label,omitempty"`
}

// Shown is what the option looks like on the form.
func (o PDFOption) Shown() string {
	if o.Label != "" {
		return o.Label
	}
	return o.Value
}

// PDFField is one field of a form.
type PDFField struct {
	// Name is the field's full name, its parents' names before it with dots.
	Name string `json:"name"`
	Kind string `json:"type"`
	// Label is the field's description for people, if it has one.
	Label string `json:"label,omitempty"`
	// Value is the text, the choice, or for a check box or radio buttons
	// the name of the state that is on, PDFOff when none is.
	Value string `json:"value"`
	// Values are the choices of a list that takes several.
	Values      []string    `json:"values,omitempty"`
	Options     []PDFOption `json:"options,omitempty"`
	Page        int         `json:"page,omitempty"` // from 1, 0 when not known
	ReadOnly    bool        `json:"readOnly,omitempty"`
	Required    bool        `json:"required,omitempty"`
	Multiline   bool        `json:"multiline,omitempty"`
	MultiSelect bool        `json:"multiSelect,omitempty"`
	// Editable is a drop-down that takes text of its own too.
	Editable bool `json:"editable,omitempty"`
	MaxLen   int  `json:"maxLength,omitempty"`
}

// Checked reports whether a check box is on.
func (fd PDFField) Checked() bool { return fd.Value != "" && fd.Value != PDFOff }

type pdfFormField struct {
	PDFField
	node    *pdfFormNode
	ref     int   // the field's object
	widgets []int // the objects of its widgets: ref itself when they are one
	ons     []string
}

type pdfFormNode struct {
	d      pdfDict
	parent *pdfFormNode
}

// inherit is a field's key, or its parents' when it has none.
func (f *pdfFile) inherit(n *pdfFormNode, key pdfName) any {
	for ; n != nil; n = n.parent {
		if v, ok := n.d[key]; ok {
			return f.get(v)
		}
	}
	return nil
}

type pdfForm struct {
	f       *pdfFile
	data    []byte
	acro    pdfDict
	acroRef int // 0 when the catalogue holds the form's dictionary itself
	fields  []*pdfFormField
}

// ReadPDFForm lists the fields of the form of the PDF at path, none when it
// has no form.
func ReadPDFForm(ctx context.Context, path string) ([]PDFField, error) {
	data, err := readPDFFile(path)
	if err != nil {
		return nil, err
	}
	return PDFFormFields(ctx, data)
}

// PDFFormFields lists the fields of the form of a PDF, none when it has no
// form.
func PDFFormFields(ctx context.Context, data []byte) ([]PDFField, error) {
	if !isPDF(data) {
		return nil, errNotPDF
	}
	form, err := parsePDFForm(ctx, data)
	if err != nil {
		return nil, err
	}
	return form.list(), nil
}

// FillPDFForm writes to dst the PDF at src with the fields named in values
// filled in. dst may be src.
func FillPDFForm(ctx context.Context, src, dst string, values map[string][]string) error {
	data, err := readPDFFile(src)
	if err != nil {
		return err
	}
	out, err := FillPDFFormData(ctx, data, values)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(src); err == nil {
		mode = info.Mode().Perm()
	}
	return fsutil.WriteFile(dst, out, mode)
}

// FillPDFFormData is a PDF with the fields named in values filled in: one
// value for most fields, several for a list that takes several.
func FillPDFFormData(ctx context.Context, data []byte, values map[string][]string) ([]byte, error) {
	if !isPDF(data) {
		return nil, errNotPDF
	}
	form, err := parsePDFForm(ctx, data)
	if err != nil {
		return nil, err
	}
	if len(form.fields) == 0 {
		return nil, ErrPDFNoForm
	}
	out, err := form.fill(values)
	if err != nil {
		return nil, err
	}
	return out, ctx.Err()
}

var errNotPDF = errors.New("不是 PDF 文件")

func isPDF(data []byte) bool {
	return bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-"))
}

func readPDFFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxPDFBytes {
		return nil, errors.New("PDF 超过 256 MiB，读不了表单")
	}
	return os.ReadFile(path)
}

func parsePDFForm(ctx context.Context, data []byte) (form *pdfForm, err error) {
	defer func() {
		if recover() != nil { // anyone's file: one that breaks the reader is not the end of Alcove
			form, err = nil, errPDFBroken
		}
	}()
	f := readPDF(ctx, data)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.encrypted {
		return nil, ErrPDFLocked
	}
	cat := f.dict(f.root)
	if cat == nil {
		return nil, errPDFBroken
	}
	form = &pdfForm{f: f, data: data}
	v := cat["AcroForm"]
	if r, ok := v.(pdfRef); ok {
		form.acroRef = int(r)
	}
	form.acro = f.dict(v)
	if form.acro == nil {
		return form, nil
	}
	if _, ok := form.acro["XFA"]; ok {
		return nil, ErrPDFXFA
	}
	pages := form.annotPages()
	seen := map[int]bool{}
	var walk func(kids pdfArray, parent *pdfFormNode, name string, depth int)
	walk = func(kids pdfArray, parent *pdfFormNode, name string, depth int) {
		if depth > maxPDFDepth {
			return
		}
		for _, k := range kids {
			r, ok := k.(pdfRef)
			if !ok || seen[int(r)] || len(form.fields) >= 10000 {
				continue
			}
			seen[int(r)] = true
			d := f.dict(r)
			if d == nil {
				continue
			}
			n := &pdfFormNode{d: d, parent: parent}
			full := name
			t, named := f.get(d["T"]).(pdfStr)
			if named {
				if full != "" {
					full += "."
				}
				full += pdfText(t)
			} else if parent == nil {
				continue // a widget of no field
			}
			sub := f.array(d["Kids"])
			if slices.ContainsFunc(sub, func(k any) bool { _, ok := f.dict(k)["T"]; return ok }) {
				walk(sub, n, full, depth+1)
				continue
			}
			fd := &pdfFormField{node: n, ref: int(r)}
			fd.Name = full
			for _, k := range sub {
				if w, ok := k.(pdfRef); ok && f.dict(w) != nil {
					fd.widgets = append(fd.widgets, int(w))
				}
			}
			if len(sub) == 0 {
				fd.widgets = []int{int(r)}
			}
			if form.describe(fd) {
				for _, w := range fd.widgets {
					if p := pages[w]; p > 0 {
						fd.Page = p
						break
					}
				}
				form.fields = append(form.fields, fd)
			}
		}
	}
	walk(f.array(form.acro["Fields"]), nil, "", 0)
	return form, nil
}

// describe reads what kind of field fd is, its value and its options; false
// for a push button and for what is no field.
func (form *pdfForm) describe(fd *pdfFormField) bool {
	f, n := form.f, fd.node
	flags := int(f.num(f.inherit(n, "Ff"), 0))
	fd.ReadOnly = flags&1 != 0
	fd.Required = flags&2 != 0
	if t, ok := f.get(n.d["TU"]).(pdfStr); ok {
		fd.Label = pdfText(t)
	}
	value := f.inherit(n, "V")
	switch f.inherit(n, "FT") {
	case pdfName("Tx"):
		fd.Kind = PDFFieldText
		fd.Multiline = flags&(1<<12) != 0
		fd.MaxLen = int(f.num(f.inherit(n, "MaxLen"), 0))
		if s, ok := value.(pdfStr); ok {
			fd.Value = pdfText(s)
		}
	case pdfName("Btn"):
		if flags&(1<<16) != 0 {
			return false // a push button
		}
		fd.Kind = PDFFieldCheckbox
		if flags&(1<<15) != 0 {
			fd.Kind = PDFFieldRadio
		}
		labels := f.array(f.inherit(n, "Opt"))
		for i, w := range fd.widgets {
			on := form.onState(w)
			fd.ons = append(fd.ons, on)
			if on == "" || slices.ContainsFunc(fd.Options, func(o PDFOption) bool { return o.Value == on }) {
				continue
			}
			o := PDFOption{Value: on}
			if len(labels) == len(fd.widgets) {
				if s, ok := f.get(labels[i]).(pdfStr); ok && pdfText(s) != on {
					o.Label = pdfText(s)
				}
			}
			fd.Options = append(fd.Options, o)
		}
		fd.Value = PDFOff
		if v, ok := value.(pdfName); ok && v != "" {
			fd.Value = string(v)
		} else {
			for _, w := range fd.widgets {
				if as, ok := f.get(f.dict(pdfRef(w))["AS"]).(pdfName); ok && as != PDFOff && as != "" {
					fd.Value = string(as)
				}
			}
		}
	case pdfName("Ch"):
		fd.Kind = PDFFieldList
		if flags&(1<<17) != 0 {
			fd.Kind = PDFFieldCombo
			fd.Editable = flags&(1<<18) != 0
		} else {
			fd.MultiSelect = flags&(1<<21) != 0
		}
		for _, o := range f.array(f.inherit(n, "Opt")) {
			switch o := f.get(o).(type) {
			case pdfStr:
				fd.Options = append(fd.Options, PDFOption{Value: pdfText(o)})
			case pdfArray:
				if len(o) < 2 {
					continue
				}
				v, _ := f.get(o[0]).(pdfStr)
				l, _ := f.get(o[1]).(pdfStr)
				opt := PDFOption{Value: pdfText(v)}
				if s := pdfText(l); s != opt.Value {
					opt.Label = s
				}
				fd.Options = append(fd.Options, opt)
			}
		}
		switch v := value.(type) {
		case pdfStr:
			fd.Value = pdfText(v)
		case pdfArray:
			for _, s := range v {
				if s, ok := f.get(s).(pdfStr); ok {
					fd.Values = append(fd.Values, pdfText(s))
				}
			}
			if len(fd.Values) > 0 {
				fd.Value = fd.Values[0]
			}
		}
		if fd.MultiSelect && len(fd.Values) == 0 && fd.Value != "" {
			fd.Values = []string{fd.Value}
		}
	case pdfName("Sig"):
		fd.Kind = PDFFieldSignature
		fd.ReadOnly = true
	default:
		return false
	}
	return true
}

// onState is the name of the state a widget shows when it is on.
func (form *pdfForm) onState(w int) string {
	f := form.f
	ap := f.dict(f.dict(pdfRef(w))["AP"])
	var names []string
	for _, k := range []pdfName{"N", "D"} {
		for name := range f.dict(ap[k]) {
			if name != PDFOff {
				names = append(names, string(name))
			}
		}
		if len(names) > 0 {
			break
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// annotPages is the page of each annotation, from 1.
func (form *pdfForm) annotPages() map[int]int {
	f := form.f
	out := map[int]int{}
	page := 0
	seen := map[pdfRef]bool{}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if r, ok := v.(pdfRef); ok {
			if seen[r] {
				return
			}
			seen[r] = true
		}
		d := f.dict(v)
		if d == nil || depth > maxPDFDepth || page >= maxPDFPages {
			return
		}
		if kids, ok := f.get(d["Kids"]).(pdfArray); ok {
			for _, k := range kids {
				walk(k, depth+1)
			}
			return
		}
		page++
		for _, a := range f.array(d["Annots"]) {
			if r, ok := a.(pdfRef); ok && out[int(r)] == 0 {
				out[int(r)] = page
			}
		}
	}
	walk(f.dict(f.root)["Pages"], 0)
	return out
}

// list is the form's fields, each name once.
func (form *pdfForm) list() []PDFField {
	out := []PDFField{}
	seen := map[string]bool{}
	for _, fd := range form.fields {
		if !seen[fd.Name] {
			seen[fd.Name] = true
			out = append(out, fd.PDFField)
		}
	}
	return out
}

type pdfNewObj struct {
	num    int
	d      pdfDict
	stream []byte
}

type pdfFill struct {
	form    *pdfForm
	changed map[int]bool
	added   []pdfNewObj
	next    int
}

func (w *pdfFill) touch(ref int) { w.changed[ref] = true }

// fill is the file with the fields filled in, values by field name.
func (form *pdfForm) fill(values map[string][]string) ([]byte, error) {
	f := form.f
	x, err := pdfReadXref(form.data)
	if err != nil {
		return nil, err
	}
	w := &pdfFill{form: form, changed: map[int]bool{}, next: x.size}
	for n := range f.objs {
		w.next = max(w.next, n+1)
	}
	var problems []string
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		found := false
		for _, fd := range form.fields {
			if fd.Name != name {
				continue
			}
			found = true
			if err := w.set(fd, values[name]); err != nil {
				problems = append(problems, fmt.Sprintf("%s：%v", name, err))
				break
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("没有叫 %s 的字段", name))
		}
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "；"))
	}
	if len(w.changed) == 0 {
		return form.data, nil
	}
	// The values are new; the appearances a viewer has not been given are
	// for it to draw.
	form.acro["NeedAppearances"] = pdfOp("true")
	if form.acroRef > 0 {
		w.touch(form.acroRef)
	} else if r, ok := f.root.(pdfRef); ok {
		w.touch(int(r))
	} else {
		return nil, errPDFXref
	}
	return w.write(x)
}

var (
	pdfYes = []string{"true", "yes", "on", "1", "checked", "x", "是", "勾选", "选中"}
	pdfNo  = []string{"false", "no", "off", "0", "unchecked", "", "否", "不勾选", "不选"}
)

// set fills in one field.
func (w *pdfFill) set(fd *pdfFormField, vals []string) error {
	f := w.form.f
	if fd.Kind == PDFFieldSignature {
		return errors.New("签名字段不能这样填写")
	}
	if fd.ReadOnly {
		return errors.New("这个字段是只读的")
	}
	if len(vals) > 1 && !fd.MultiSelect {
		return errors.New("这个字段只能填一个值")
	}
	one := ""
	if len(vals) > 0 {
		one = vals[0]
	}
	if o, ok := f.objs[fd.ref]; ok && o.stream != nil {
		return errPDFBroken
	}
	switch fd.Kind {
	case PDFFieldText:
		if !fd.Multiline {
			one = strings.Join(strings.Fields(strings.ReplaceAll(one, "\r", "")), " ")
		}
		if fd.MaxLen > 0 && utf8.RuneCountInString(one) > fd.MaxLen {
			return fmt.Errorf("最多 %d 个字", fd.MaxLen)
		}
		fd.node.d["V"] = pdfTextValue(one)
		w.touch(fd.ref)
		for _, wd := range fd.widgets {
			w.appearance(fd, wd, one)
		}
		fd.Value = one
	case PDFFieldCheckbox, PDFFieldRadio:
		state := ""
		low := strings.ToLower(strings.TrimSpace(one))
		for _, o := range fd.Options {
			if one == o.Value || one == o.Label && o.Label != "" {
				state = o.Value
			}
		}
		switch {
		case state != "":
		case low == strings.ToLower(PDFOff) || slices.Contains(pdfNo, low):
			state = PDFOff
		case fd.Kind == PDFFieldCheckbox && slices.Contains(pdfYes, low) && len(fd.Options) > 0:
			state = fd.Options[0].Value
		default:
			var shown []string
			for _, o := range fd.Options {
				shown = append(shown, o.Shown())
			}
			if fd.Kind == PDFFieldCheckbox {
				return fmt.Errorf("勾选框只能填 true 或 false（或 %s / Off）", strings.Join(shown, " / "))
			}
			return fmt.Errorf("只能选 %s 之一，或 Off", strings.Join(shown, "、"))
		}
		fd.node.d["V"] = pdfName(state)
		w.touch(fd.ref)
		for i, wd := range fd.widgets {
			as := pdfName(PDFOff)
			if fd.ons[i] == state && state != PDFOff {
				as = pdfName(state)
			}
			f.dict(pdfRef(wd))["AS"] = as
			w.touch(wd)
		}
		fd.Value = state
	case PDFFieldCombo, PDFFieldList:
		var chosen []string
		var picks pdfArray
		for _, v := range vals {
			i := slices.IndexFunc(fd.Options, func(o PDFOption) bool { return o.Value == v })
			if i < 0 {
				i = slices.IndexFunc(fd.Options, func(o PDFOption) bool { return o.Label == v && v != "" })
			}
			switch {
			case i >= 0:
				chosen = append(chosen, fd.Options[i].Value)
				picks = append(picks, float64(i))
			case v == "" || fd.Editable:
				if v != "" {
					chosen = append(chosen, v)
				}
			default:
				var shown []string
				for _, o := range fd.Options {
					shown = append(shown, o.Shown())
				}
				return fmt.Errorf("“%s”不在可选项里，可选：%s", v, strings.Join(shown, "、"))
			}
		}
		switch {
		case len(chosen) == 0:
			delete(fd.node.d, "V")
		case fd.MultiSelect:
			a := pdfArray{}
			for _, s := range chosen {
				a = append(a, pdfTextValue(s))
			}
			fd.node.d["V"] = a
		default:
			fd.node.d["V"] = pdfTextValue(chosen[0])
		}
		delete(fd.node.d, "I")
		if fd.Kind == PDFFieldList && len(picks) > 0 {
			slices.SortFunc(picks, func(a, b any) int { return int(a.(float64) - b.(float64)) })
			fd.node.d["I"] = picks
		}
		w.touch(fd.ref)
		shown := ""
		if len(chosen) > 0 {
			shown = chosen[0]
			if i := slices.IndexFunc(fd.Options, func(o PDFOption) bool { return o.Value == shown }); i >= 0 {
				shown = fd.Options[i].Shown()
			}
		}
		for _, wd := range fd.widgets {
			if fd.Kind == PDFFieldCombo {
				w.appearance(fd, wd, shown)
			} else {
				delete(f.dict(pdfRef(wd)), "AP")
				w.touch(wd)
			}
		}
		fd.Value, fd.Values = "", nil
		if len(chosen) > 0 {
			fd.Value = chosen[0]
		}
		if fd.MultiSelect {
			fd.Values = chosen
		}
	}
	return nil
}

// appearance gives a widget a drawing of text, in the font its form names,
// when it is text that font has; otherwise it takes the widget's drawing
// away, for the viewer to draw.
func (w *pdfFill) appearance(fd *pdfFormField, ref int, text string) {
	f, form := w.form.f, w.form
	wd := f.dict(pdfRef(ref))
	w.touch(ref)
	delete(wd, "AP")
	for _, r := range text {
		if (r < 0x20 || r > 0x7e) && r != '\n' {
			return
		}
	}
	da, _ := f.get(wd["DA"]).(pdfStr)
	if da == nil {
		da, _ = f.inherit(fd.node, "DA").(pdfStr)
	}
	if da == nil {
		da, _ = f.get(form.acro["DA"]).(pdfStr)
	}
	rect := f.array(wd["Rect"])
	if da == nil || len(rect) != 4 || f.num(f.dict(wd["MK"])["R"], 0) != 0 {
		return
	}
	width := abs64(f.num(rect[2], 0) - f.num(rect[0], 0))
	height := abs64(f.num(rect[3], 0) - f.num(rect[1], 0))
	if width <= 4 || height <= 4 {
		return
	}
	// The font and the colour the field asks for.
	var font pdfName
	size := 0.0
	var colour, args []string
	l := &pdfLexer{b: da, content: true}
	for {
		v, ok := l.next(0)
		if !ok {
			break
		}
		switch v := v.(type) {
		case pdfOp:
			switch v {
			case "Tf":
				if len(args) == 2 {
					font = pdfName(strings.TrimPrefix(args[0], "/"))
					size, _ = strconv.ParseFloat(args[1], 64)
				}
			case "g", "rg", "k":
				colour = append(append(colour, args...), string(v))
			}
			args = nil
		case pdfName:
			args = append(args, "/"+string(v))
		case float64:
			args = append(args, pdfNum(v))
		default:
			args = append(args, "")
		}
	}
	fontRef := f.dict(f.dict(form.acro["DR"])["Font"])[font]
	if font == "" || fontRef == nil {
		return
	}
	lines := strings.Split(text, "\n")
	if size <= 0 {
		size = min(12, max(4, (height-4)*0.75))
		if len(lines) > 1 || fd.Multiline {
			size = min(size, 10)
		}
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "/Tx BMC\nq\n1 1 %s %s re W n\nBT\n/%s %s Tf %s\n", pdfNum(width-2), pdfNum(height-2), pdfNameText(font), pdfNum(size), strings.Join(colour, " "))
	if fd.Multiline {
		fmt.Fprintf(&b, "2 %s Td\n", pdfNum(height-2-size))
	} else {
		fmt.Fprintf(&b, "2 %s Td\n", pdfNum((height-size*0.72)/2))
	}
	for i, line := range lines {
		if i > 0 {
			fmt.Fprintf(&b, "0 %s Td\n", pdfNum(-size*1.15))
		}
		fmt.Fprintf(&b, "<%x> Tj\n", line)
	}
	b.WriteString("ET\nQ\nEMC\n")
	num := w.next
	w.next++
	w.added = append(w.added, pdfNewObj{num: num, stream: b.Bytes(), d: pdfDict{
		"Type": pdfName("XObject"), "Subtype": pdfName("Form"),
		"BBox":      pdfArray{0.0, 0.0, width, height},
		"Resources": pdfDict{"Font": pdfDict{font: fontRef}},
	}})
	wd["AP"] = pdfDict{"N": pdfRef(num)}
}

func abs64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// pdfXref is where a file's last cross-reference section is, and what its
// trailer says.
type pdfXref struct {
	at      int
	stream  bool
	trailer pdfDict
	size    int
}

func pdfReadXref(data []byte) (pdfXref, error) {
	i := bytes.LastIndex(data, []byte("startxref"))
	if i < 0 {
		return pdfXref{}, errPDFXref
	}
	l := &pdfLexer{b: data, i: i + len("startxref"), content: true}
	v, _ := l.next(0)
	at, ok := v.(float64)
	if !ok || at <= 0 || int(at) >= len(data) {
		return pdfXref{}, errPDFXref
	}
	x := pdfXref{at: int(at)}
	l = &pdfLexer{b: data, i: x.at}
	l.space()
	if bytes.HasPrefix(data[l.i:], []byte("xref")) {
		k := bytes.Index(data[l.i:], []byte("trailer"))
		if k < 0 {
			return pdfXref{}, errPDFXref
		}
		l.i += k + len("trailer")
		v, _ := l.next(0)
		x.trailer, _ = v.(pdfDict)
	} else {
		l.content = true // "12 0 obj"
		a, _ := l.next(0)
		b, _ := l.next(0)
		o, _ := l.next(0)
		_, isNum := a.(float64)
		_, isGen := b.(float64)
		if !isNum || !isGen || o != pdfOp("obj") {
			return pdfXref{}, errPDFXref
		}
		l.content = false
		v, _ := l.next(0)
		d, _ := v.(pdfDict)
		if d["Type"] != pdfName("XRef") {
			return pdfXref{}, errPDFXref
		}
		x.trailer, x.stream = d, true
	}
	if x.trailer == nil || x.trailer["Root"] == nil {
		return pdfXref{}, errPDFXref
	}
	if n, ok := x.trailer["Size"].(float64); ok && n > 0 {
		x.size = int(n)
	}
	return x, nil
}

// write is the file with the changed and added objects after it.
func (w *pdfFill) write(x pdfXref) ([]byte, error) {
	f := w.form.f
	var b bytes.Buffer
	b.Write(w.form.data)
	if !bytes.HasSuffix(w.form.data, []byte("\n")) {
		b.WriteByte('\n')
	}
	type entry struct{ num, gen, at int }
	var entries []entry
	nums := make([]int, 0, len(w.changed))
	for n := range w.changed {
		nums = append(nums, n)
	}
	slices.Sort(nums)
	for _, n := range nums {
		o := f.objs[n]
		entries = append(entries, entry{n, o.gen, b.Len()})
		fmt.Fprintf(&b, "%d %d obj\n", n, o.gen)
		f.writeValue(&b, o.v)
		b.WriteString("\nendobj\n")
	}
	for _, o := range w.added {
		entries = append(entries, entry{o.num, 0, b.Len()})
		o.d["Length"] = float64(len(o.stream))
		fmt.Fprintf(&b, "%d 0 obj\n", o.num)
		f.writeValue(&b, o.d)
		b.WriteString("\nstream\n")
		b.Write(o.stream)
		b.WriteString("\nendstream\nendobj\n")
	}
	size := w.next
	trailer := pdfDict{"Root": x.trailer["Root"], "Prev": float64(x.at)}
	for _, k := range []pdfName{"Info", "ID"} {
		if v, ok := x.trailer[k]; ok {
			trailer[k] = v
		}
	}
	// Runs of numbers one after another.
	runs := func() [][]entry {
		var out [][]entry
		for i, e := range entries {
			if i > 0 && entries[i-1].num+1 == e.num {
				out[len(out)-1] = append(out[len(out)-1], e)
			} else {
				out = append(out, []entry{e})
			}
		}
		return out
	}
	at := b.Len()
	if x.stream {
		self := size
		size++
		entries = append(entries, entry{self, 0, at})
		slices.SortFunc(entries, func(a, b entry) int { return a.num - b.num })
		var body []byte
		index := pdfArray{}
		for _, run := range runs() {
			index = append(index, float64(run[0].num), float64(len(run)))
			for _, e := range run {
				body = append(body, 1)
				body = binary.BigEndian.AppendUint32(body, uint32(e.at))
				body = binary.BigEndian.AppendUint16(body, uint16(e.gen))
			}
		}
		trailer["Type"] = pdfName("XRef")
		trailer["Size"] = float64(size)
		trailer["W"] = pdfArray{1.0, 4.0, 2.0}
		trailer["Index"] = index
		trailer["Length"] = float64(len(body))
		fmt.Fprintf(&b, "%d 0 obj\n", self)
		f.writeValue(&b, trailer)
		b.WriteString("\nstream\n")
		b.Write(body)
		b.WriteString("\nendstream\nendobj\n")
	} else {
		slices.SortFunc(entries, func(a, b entry) int { return a.num - b.num })
		b.WriteString("xref\n")
		for _, run := range runs() {
			fmt.Fprintf(&b, "%d %d\n", run[0].num, len(run))
			for _, e := range run {
				fmt.Fprintf(&b, "%010d %05d n\r\n", e.at, e.gen)
			}
		}
		trailer["Size"] = float64(size)
		b.WriteString("trailer\n")
		f.writeValue(&b, trailer)
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "startxref\n%d\n%%%%EOF\n", at)
	return b.Bytes(), nil
}

// writeValue writes a value as a PDF file holds it.
func (f *pdfFile) writeValue(b *bytes.Buffer, v any) {
	switch v := v.(type) {
	case pdfName:
		b.WriteString("/" + pdfNameText(v))
	case pdfStr:
		fmt.Fprintf(b, "<%x>", []byte(v))
	case pdfRef:
		fmt.Fprintf(b, "%d %d R", int(v), f.objs[int(v)].gen)
	case float64:
		b.WriteString(pdfNum(v))
	case pdfOp:
		b.WriteString(string(v))
	case pdfArray:
		b.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(' ')
			}
			f.writeValue(b, e)
		}
		b.WriteByte(']')
	case pdfDict:
		keys := make([]pdfName, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString("<<")
		for _, k := range keys {
			b.WriteString(" /" + pdfNameText(k) + " ")
			f.writeValue(b, v[k])
		}
		b.WriteString(" >>")
	default:
		b.WriteString("null")
	}
}

func pdfNameText(n pdfName) string {
	var s strings.Builder
	for _, c := range []byte(n) {
		if c < 0x21 || c > 0x7e || c == '#' || pdfDelim(c) {
			fmt.Fprintf(&s, "#%02X", c)
		} else {
			s.WriteByte(c)
		}
	}
	return s.String()
}

func pdfNum(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 4, 64), "0"), ".")
}

// pdfTextValue is s as a PDF text string: the bytes for ASCII, UTF-16
// otherwise.
func pdfTextValue(s string) pdfStr {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return pdfStr(s)
	}
	out := pdfStr{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.BigEndian.AppendUint16(out, u)
	}
	return out
}

// pdfDocRunes are PDFDocEncoding's codes 0x80 to 0xA0; the others are
// Latin-1's.
var pdfDocRunes = []rune("•†‡…—–ƒ⁄‹›−‰„“”‘’‚™ﬁﬂŁŒŠŸŽıłœšž�€")

// pdfText reads a PDF text string.
func pdfText(s pdfStr) string {
	switch {
	case len(s) >= 2 && s[0] == 0xfe && s[1] == 0xff:
		u := make([]uint16, 0, len(s)/2)
		for i := 2; i+1 < len(s); i += 2 {
			u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
		}
		return string(utf16.Decode(u))
	case bytes.HasPrefix(s, []byte{0xef, 0xbb, 0xbf}):
		return string(s[3:])
	case utf8.Valid(s):
		return string(s)
	}
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 0x80 && c <= 0xa0:
			b.WriteRune(pdfDocRunes[c-0x80])
		default:
			b.WriteRune(rune(c))
		}
	}
	return b.String()
}
