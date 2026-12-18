package shell

import (
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

func TestPDFFormChanges(t *testing.T) {
	p := &pdfFormState{fields: []editorx.PDFField{
		{Name: "name", Kind: editorx.PDFFieldText, Value: "Ada"},
		{Name: "agree", Kind: editorx.PDFFieldCheckbox, Value: editorx.PDFOff, Options: []editorx.PDFOption{{Value: "Yes"}}},
		{Name: "fruit", Kind: editorx.PDFFieldList, MultiSelect: true, Values: []string{"pear"}},
		{Name: "id", Kind: editorx.PDFFieldText, Value: "A-1", ReadOnly: true},
	}}
	p.reset()
	if got := p.changes(); len(got) != 0 {
		t.Fatalf("changes before any: %v", got)
	}
	p.vals[0], p.vals[1], p.vals[3] = "Grace", "Yes", "B-2"
	p.picks[2] = []string{"apple", "pear"}
	want := map[string][]string{"name": {"Grace"}, "agree": {"Yes"}, "fruit": {"apple", "pear"}}
	if got := p.changes(); !maps.EqualFunc(got, want, func(a, b []string) bool { return len(a) == len(b) && (len(a) == 0 || a[0] == b[0]) }) {
		t.Errorf("changes %v, want %v", got, want)
	}
	p.reset()
	if got := p.changes(); len(got) != 0 {
		t.Errorf("changes after reset: %v", got)
	}
}

// A previewed form is filled in and saved as a new file.
func TestPDFFormBar(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	data, err := os.ReadFile("../app/testdata/form.pdf")
	if err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "form.pdf"), filepath.Join(dir, "filled.pdf")
	os.WriteFile(src, data, 0o644)
	info, _ := os.Stat(src)
	fp := &filePreviewState{path: src, meta: filepreview.FileMeta{Path: src, Name: "form.pdf", Kind: filepreview.KindPDF, Size: info.Size(), ModTime: info.ModTime()}}
	s.SaveFile = func(string) (string, error) { return dst, nil }
	tt := webPart(s, func(c *ui.Context, pal *palette) {
		s.pdfFormBar(c, pal, v, fp)
	})
	tt.Frame()
	tt.Frame()
	if !tt.HasText("这份 PDF 有 7 个表单字段") {
		t.Fatalf("no form: %v", tt.Texts())
	}
	clickWeb(t, tt, "填写表单")
	for _, want := range []string{"Full name", "person.notes", "agree", "（不选）", "pear"} {
		if !tt.HasText(want) {
			t.Errorf("%q not shown: %v", want, tt.Texts())
		}
	}
	clickWeb(t, tt, "agree")
	clickWeb(t, tt, "L")
	if os.Getenv("PDF_FORM_SHOT") != "" {
		f, _ := os.Create(os.Getenv("PDF_FORM_SHOT"))
		png.Encode(f, tt.Image())
		f.Close()
	}
	if got := fp.pdfForm.changes(); len(got) != 2 || got["agree"][0] != "Yes" {
		t.Fatalf("changes %v", got)
	}
	clickWeb(t, tt, "另存为…")
	for range 200 {
		tt.Frame()
		if fp.pdfForm.saved != "" || fp.pdfForm.note != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fp.pdfForm.saved != dst {
		t.Fatalf("not saved: %q", fp.pdfForm.note)
	}
	fields, err := editorx.ReadPDFForm(t.Context(), dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if f.Name == "agree" && !f.Checked() || f.Name == "size" && f.Value != "L" {
			t.Errorf("saved %+v", f)
		}
	}
}
