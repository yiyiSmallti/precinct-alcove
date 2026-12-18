package editorx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// formObjects is a one-page form with a field of each kind; object 1 is the
// catalogue.
func formObjects(acroExtra string) []string {
	return []string{
		"<< /Type /Catalog /Pages 2 0 R /AcroForm 4 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Annots [6 0 R 7 0 R 8 0 R 10 0 R 11 0 R 12 0 R 13 0 R 14 0 R 15 0 R 16 0 R] >>",
		"<< /Fields [9 0 R 8 0 R 10 0 R 13 0 R 14 0 R 15 0 R 16 0 R] /DR << /Font << /Helv 5 0 R >> >> /DA (/Helv 0 Tf 0 g) " + acroExtra + " >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		// 6, 7: person.name and person.notes, under 9.
		"<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /TU (Full name) /Parent 9 0 R /Rect [50 700 250 720] /P 3 0 R /V <FEFF5F204E09> >>",
		"<< /Type /Annot /Subtype /Widget /FT /Tx /T (notes) /Ff 4096 /Parent 9 0 R /Rect [50 600 250 680] /P 3 0 R >>",
		// 8: a check box.
		"<< /Type /Annot /Subtype /Widget /FT /Btn /T (agree) /Rect [50 560 62 572] /V /Off /AS /Off /AP << /N << /Yes 17 0 R /Off 17 0 R >> >> >>",
		"<< /T (person) /Kids [6 0 R 7 0 R] >>",
		// 10: radio buttons with two widgets, 11 and 12.
		"<< /FT /Btn /Ff 49152 /T (size) /V /M /Kids [11 0 R 12 0 R] >>",
		"<< /Type /Annot /Subtype /Widget /Parent 10 0 R /Rect [50 520 62 532] /AS /M /AP << /N << /M 17 0 R /Off 17 0 R >> >> >>",
		"<< /Type /Annot /Subtype /Widget /Parent 10 0 R /Rect [70 520 82 532] /AS /Off /AP << /N << /L 17 0 R /Off 17 0 R >> >> >>",
		// 13: a drop-down, export values with labels; 14: a list of several.
		"<< /Type /Annot /Subtype /Widget /FT /Ch /Ff 131072 /T (country) /Opt [[(cn) (China)] [(fr) (France)]] /Rect [50 480 250 500] >>",
		"<< /Type /Annot /Subtype /Widget /FT /Ch /Ff 2097152 /T (fruit) /Opt [(apple) (pear) (plum)] /V [(pear)] /Rect [50 400 250 470] >>",
		// 15: read only; 16: a push button, which is no field to fill.
		"<< /Type /Annot /Subtype /Widget /FT /Tx /Ff 1 /T (id) /V (A-1) /Rect [50 360 250 380] >>",
		"<< /Type /Annot /Subtype /Widget /FT /Btn /Ff 65536 /T (go) /Rect [50 320 100 340] >>",
		"<< /Type /XObject /Subtype /Form /BBox [0 0 12 12] /Length 0 >>\nstream\n\nendstream",
	}
}

// classicPDF writes objs, from 1, with a cross-reference table.
func classicPDF(objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	at := make([]int, len(objs))
	for i, o := range objs {
		at[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f\r\n", len(objs)+1)
	for _, a := range at {
		fmt.Fprintf(&b, "%010d 00000 n\r\n", a)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /ID [<0102> <0102>] >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// streamPDF puts the objects that are no streams in an object stream, with a
// cross-reference stream.
func streamPDF(objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	n := len(objs)
	objStm, xref := n+1, n+2
	type loc struct{ kind, a, b int }
	locs := make([]loc, xref+1)
	head, body, k := "", "", 0
	for i, o := range objs {
		if strings.Contains(o, "stream") {
			locs[i+1] = loc{1, b.Len(), 0}
			fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
			continue
		}
		head += fmt.Sprintf("%d %d ", i+1, len(body))
		body += o + "\n"
		locs[i+1] = loc{2, objStm, k}
		k++
	}
	locs[objStm] = loc{1, b.Len(), 0}
	fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", objStm, pdfStream(fmt.Sprintf("/Type /ObjStm /N %d /First %d /Filter /FlateDecode", k, len(head)), flate(head+body)))
	locs[xref] = loc{1, b.Len(), 0}
	var rows []byte
	for i, l := range locs {
		if i == 0 {
			rows = append(rows, 0, 0, 0, 0, 0, 0xff, 0xff)
			continue
		}
		rows = append(rows, byte(l.kind))
		rows = binary.BigEndian.AppendUint32(rows, uint32(l.a))
		rows = binary.BigEndian.AppendUint16(rows, uint16(l.b))
	}
	fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n", xref,
		pdfStream(fmt.Sprintf("/Type /XRef /Size %d /W [1 4 2] /Root 1 0 R", xref+1), string(rows)), locs[xref].a)
	return b.Bytes()
}

func fieldsOf(t *testing.T, data []byte) map[string]PDFField {
	t.Helper()
	form, err := parsePDFForm(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]PDFField{}
	for _, fd := range form.list() {
		out[fd.Name] = fd
	}
	return out
}

func TestPDFFormFields(t *testing.T) {
	got := fieldsOf(t, classicPDF(formObjects("")))
	names := []string{}
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	if want := []string{"agree", "country", "fruit", "id", "person.name", "person.notes", "size"}; !slices.Equal(names, want) {
		t.Fatalf("fields %v, want %v", names, want)
	}
	if f := got["person.name"]; f.Kind != PDFFieldText || f.Value != "张三" || f.Label != "Full name" || f.Page != 1 {
		t.Errorf("name: %+v", f)
	}
	if f := got["person.notes"]; !f.Multiline {
		t.Errorf("notes: %+v", f)
	}
	if f := got["agree"]; f.Kind != PDFFieldCheckbox || f.Checked() || len(f.Options) != 1 || f.Options[0].Value != "Yes" {
		t.Errorf("agree: %+v", f)
	}
	if f := got["size"]; f.Kind != PDFFieldRadio || f.Value != "M" || len(f.Options) != 2 || f.Options[1].Value != "L" {
		t.Errorf("size: %+v", f)
	}
	if f := got["country"]; f.Kind != PDFFieldCombo || f.Options[1] != (PDFOption{"fr", "France"}) {
		t.Errorf("country: %+v", f)
	}
	if f := got["fruit"]; f.Kind != PDFFieldList || !f.MultiSelect || !slices.Equal(f.Values, []string{"pear"}) {
		t.Errorf("fruit: %+v", f)
	}
	if f := got["id"]; !f.ReadOnly || f.Value != "A-1" {
		t.Errorf("id: %+v", f)
	}
}

func TestPDFFormFill(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{{"table", classicPDF(formObjects(""))}, {"stream", streamPDF(formObjects(""))}} {
		t.Run(tc.name, func(t *testing.T) {
			form, err := parsePDFForm(t.Context(), tc.data)
			if err != nil {
				t.Fatal(err)
			}
			out, err := form.fill(map[string][]string{
				"person.name":  {"Ada Lovelace"},
				"person.notes": {"第一行\n第二行"},
				"agree":        {"true"},
				"size":         {"L"},
				"country":      {"France"},
				"fruit":        {"apple", "plum"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(out, tc.data) {
				t.Fatal("the original bytes changed")
			}
			x, err := pdfReadXref(out)
			if err != nil || x.stream != (tc.name == "stream") || x.at <= len(tc.data) {
				t.Fatalf("xref %+v %v", x, err)
			}
			old, _ := pdfReadXref(tc.data)
			if x.trailer["Prev"] != float64(old.at) {
				t.Errorf("Prev %v, want %d", x.trailer["Prev"], old.at)
			}
			got := fieldsOf(t, out)
			if v := got["person.name"].Value; v != "Ada Lovelace" {
				t.Errorf("name %q", v)
			}
			if v := got["person.notes"].Value; v != "第一行\n第二行" {
				t.Errorf("notes %q", v)
			}
			if !got["agree"].Checked() || got["size"].Value != "L" || got["country"].Value != "fr" {
				t.Errorf("agree %+v size %+v country %+v", got["agree"], got["size"], got["country"])
			}
			if v := got["fruit"].Values; !slices.Equal(v, []string{"apple", "plum"}) {
				t.Errorf("fruit %v", v)
			}
			// The widgets show the choice; the ASCII name has a drawing, the
			// Chinese notes are left to the viewer.
			f := readPDF(t.Context(), out)
			if as := f.dict(pdfRef(11))["AS"]; as != pdfName(PDFOff) {
				t.Errorf("M is %v", as)
			}
			if as := f.dict(pdfRef(12))["AS"]; as != pdfName("L") {
				t.Errorf("L is %v", as)
			}
			ap := f.dict(f.dict(pdfRef(6))["AP"])
			if body := f.streamOf(ap["N"]); !bytes.Contains(body, []byte("/Helv 12 Tf")) || !bytes.Contains(body, fmt.Appendf(nil, "<%x> Tj", "Ada Lovelace")) {
				t.Errorf("name drawn as %q", body)
			}
			if _, ok := f.dict(pdfRef(7))["AP"]; ok {
				t.Error("notes kept an old drawing")
			}
			if f.dict(f.dict(f.root)["AcroForm"])["NeedAppearances"] != pdfOp("true") {
				t.Error("NeedAppearances not set")
			}
			// Filled again, after the first update.
			form, err = parsePDFForm(t.Context(), out)
			if err != nil {
				t.Fatal(err)
			}
			again, err := form.fill(map[string][]string{"agree": {"false"}, "size": {"Off"}})
			if err != nil {
				t.Fatal(err)
			}
			got = fieldsOf(t, again)
			if got["agree"].Checked() || got["size"].Value != PDFOff || got["person.name"].Value != "Ada Lovelace" {
				t.Errorf("again: %+v %+v", got["agree"], got["size"])
			}
		})
	}
}

func TestPDFFormFillErrors(t *testing.T) {
	data := classicPDF(formObjects(""))
	for values, want := range map[string]string{
		"nope=1":           "没有叫 nope 的字段",
		"id=B":             "只读",
		"country=Germany":  "不在可选项里",
		"agree=maybe":      "勾选框只能填",
		"size=XL":          "只能选",
		"person.name=a|b":  "只能填一个值",
		"fruit=apple|kiwi": "kiwi",
	} {
		name, v, _ := strings.Cut(values, "=")
		form, err := parsePDFForm(t.Context(), data)
		if err != nil {
			t.Fatal(err)
		}
		_, err = form.fill(map[string][]string{name: strings.Split(v, "|")})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", values, err, want)
		}
	}
}

func TestPDFFormRefused(t *testing.T) {
	if _, err := parsePDFForm(t.Context(), classicPDF(formObjects("/XFA 5 0 R"))); !errors.Is(err, ErrPDFXFA) {
		t.Errorf("XFA: %v", err)
	}
	locked := bytes.Replace(classicPDF(formObjects("")), []byte("/Root 1 0 R"), []byte("/Root 1 0 R /Encrypt << >>"), 1)
	if _, err := parsePDFForm(t.Context(), locked); !errors.Is(err, ErrPDFLocked) {
		t.Errorf("encrypted: %v", err)
	}
	plain := classicPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [] /Count 0 >>"})
	if got := fieldsOf(t, plain); len(got) != 0 {
		t.Errorf("no form: %v", got)
	}
}

func TestPDFFormFiles(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "in.pdf"), filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(src, classicPDF(formObjects("")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FillPDFForm(t.Context(), src, dst, map[string][]string{"agree": {"Yes"}}); err != nil {
		t.Fatal(err)
	}
	fields, err := ReadPDFForm(t.Context(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(fields, func(f PDFField) bool { return f.Name == "agree" }); i < 0 || !fields[i].Checked() {
		t.Errorf("agree not checked: %+v", fields)
	}
	plain := filepath.Join(dir, "plain.pdf")
	os.WriteFile(plain, classicPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [] /Count 0 >>"}), 0o600)
	if err := FillPDFForm(t.Context(), plain, dst, map[string][]string{"a": {"b"}}); !errors.Is(err, ErrPDFNoForm) {
		t.Errorf("no form: %v", err)
	}
}

// A file cut anywhere is refused or read; it never takes the reader down.
func TestPDFFormTruncated(t *testing.T) {
	data := streamPDF(formObjects(""))
	for n := 0; n < len(data); n += 7 {
		form, err := parsePDFForm(t.Context(), data[:n])
		if err == nil {
			_, _ = form.fill(map[string][]string{"agree": {"true"}})
		}
	}
}

// The app's tests use this form as a file.
func TestPDFFormTestdata(t *testing.T) {
	data, err := os.ReadFile("../../app/testdata/form.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, classicPDF(formObjects(""))) {
		t.Error("internal/app/testdata/form.pdf is not classicPDF(formObjects(\"\")): write it again")
	}
}
