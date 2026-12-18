package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// testdata/form.pdf is the form editorx's tests build (classicPDF of
// formObjects): a field of each kind.
func TestPDFFormTool(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile("testdata/form.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "form.pdf"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := pdfFormTool(t.Context(), dir, "alcove_pdf_form_fields", pdfFormArgs{Path: "form.pdf"})
	if err != nil || !strings.Contains(text, `"name": "person.name"`) || !strings.Contains(text, `"type": "radio"`) {
		t.Fatalf("fields: %v\n%s", err, text)
	}
	var in pdfFormArgs
	json.Unmarshal([]byte(`{"path":"form.pdf","output":"out/filled.pdf","values":{"person.name":"Ada","agree":true,"fruit":["apple","plum"],"size":"L"}}`), &in)
	if _, err := pdfFormTool(t.Context(), dir, "alcove_pdf_form_fill", in); err != nil {
		t.Fatal(err)
	}
	fields, err := editorx.ReadPDFForm(t.Context(), filepath.Join(dir, "out", "filled.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]editorx.PDFField{}
	for _, f := range fields {
		got[f.Name] = f
	}
	if got["person.name"].Value != "Ada" || !got["agree"].Checked() || got["size"].Value != "L" || len(got["fruit"].Values) != 2 {
		t.Errorf("filled: %+v", got)
	}
	// Written once: the file is there now.
	if _, err := pdfFormTool(t.Context(), dir, "alcove_pdf_form_fill", in); err == nil || !strings.Contains(err.Error(), "已经存在") {
		t.Errorf("overwrote: %v", err)
	}
	for _, bad := range []pdfFormArgs{
		{Path: "../form.pdf"},
		{Path: "/etc/hosts"},
		{Path: "form.pdf", Output: "../x.pdf", Values: map[string]any{"agree": true}},
		{Path: "form.pdf", Output: "x.txt", Values: map[string]any{"agree": true}},
	} {
		tool := "alcove_pdf_form_fields"
		if bad.Output != "" {
			tool = "alcove_pdf_form_fill"
		}
		if _, err := pdfFormTool(t.Context(), dir, tool, bad); err == nil {
			t.Errorf("%+v was allowed", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "x.pdf")); err == nil {
		t.Error("wrote outside the directory")
	}
	// Inside the directory by its absolute path.
	if _, err := pdfFormTool(t.Context(), dir, "alcove_pdf_form_fields", pdfFormArgs{Path: filepath.Join(dir, "form.pdf")}); err != nil {
		t.Error(err)
	}
}

func TestPDFFormValue(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{{"a", "a"}, {true, "true"}, {3.0, "3"}, {[]any{"x", "y"}, "x|y"}, {nil, ""}} {
		if got := strings.Join(pdfFormValue(c.in), "|"); got != c.want {
			t.Errorf("%v: %q", c.in, got)
		}
	}
}
