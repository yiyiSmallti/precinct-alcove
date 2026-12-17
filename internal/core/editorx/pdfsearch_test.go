package editorx

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func flate(s string) string {
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	_, _ = z.Write([]byte(s))
	_ = z.Close()
	return b.String()
}

func pdfStream(dict, body string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(body), body)
}

func testPDF(trailer string, objs ...string) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.5\n")
	for i, o := range objs {
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	b.WriteString("trailer\n<< " + trailer + " >>\n%%EOF\n")
	return []byte(b.String())
}

func TestPDFText(t *testing.T) {
	cmap := "1 begincodespacerange <0000> <FFFF> endcodespacerange\n2 beginbfchar <0001> <4F60> <0002> <597D> endbfchar\n1 beginbfrange <0010> <0012> <0041> endbfrange"
	// The catalogue, page tree and fonts are in an object stream.
	inner := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R 3 0 R 12 0 R] >>",
		"<< /Type /Page /Contents 8 0 R /Resources << /Font << /F 5 0 R >> >> >>",
		"<< /Type /Page /Contents [9 0 R] /Resources << /Font << /F 6 0 R >> /XObject << /X 11 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /Encoding << /Differences [1 /fi /eacute] >> /FirstChar 32 /Widths [250] >>",
		"<< /Type /Font /Subtype /Type0 /ToUnicode 10 0 R /DescendantFonts [<< /DW 1000 >>] >>",
	}
	head, body := "", ""
	for i, o := range inner {
		head += fmt.Sprintf("%d %d ", i+1, len(body))
		body += o + " "
	}
	objs := []string{"null", "null", "null", "null", "null", "null",
		pdfStream(fmt.Sprintf("/Type /ObjStm /N %d /First %d /Filter /FlateDecode", len(inner), len(head)), flate(head+body)),
		// Words apart by a move, by a kern and by a line; one word kerned.
		pdfStream("/Filter /FlateDecode", flate("BT /F 10 Tf 1 0 0 1 50 700 Tm [(He) 20 (llo)] TJ 60 0 Td (wo\\162ld) Tj 0 -12 Td [(of\\001ce) -400 (caf\\002)] TJ ET")),
		pdfStream("", "BT /F 10 Tf 50 700 Td <00010002> Tj ET q /X Do Q"),
		pdfStream("/Filter /FlateDecode", flate(cmap)),
		pdfStream("/Type /XObject /Subtype /Form", "BT /F 10 Tf 50 688 Td <0002> Tj 50 0 Td <001000110012> Tj ET"),
		"<< /Type /Page >>",
	}
	doc, err := parsePDFText(t.Context(), testPDF("/Root 1 0 R", objs...))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Pages() != 3 || doc.Blank != 1 {
		t.Errorf("%d pages, %d blank", doc.Pages(), doc.Blank)
	}
	// The page tree's order, not the file's; a Chinese line break is no space.
	if got := string(doc.pages[0]); got != "你好好 ABC" {
		t.Errorf("page 1: %q", got)
	}
	if got := string(doc.pages[1]); got != "Hello world office café" {
		t.Errorf("page 2: %q", got)
	}
	if m := doc.Search("WORLD  office", false); len(m) != 1 || m[0].Page != 2 || !strings.Contains(m[0].Snippet, "world") {
		t.Errorf("search: %+v", m)
	}
	if m := doc.Search("WORLD", true); len(m) != 0 {
		t.Errorf("case: %+v", m)
	}
	if m := doc.Search("好", false); len(m) != 2 {
		t.Errorf("Chinese: %+v", m)
	}
}

func TestPDFTextRefuses(t *testing.T) {
	if _, err := parsePDFText(t.Context(), testPDF("/Root 1 0 R /Encrypt 3 0 R", "<< /Pages 2 0 R >>", "<< /Type /Page >>")); err == nil || !strings.Contains(err.Error(), "加了密") {
		t.Errorf("an encrypted file: %v", err)
	}
	for _, s := range []string{"", "not a pdf", "1 0 obj << /Type /Page /Contents 1 0 R", "1 0 obj " + strings.Repeat("[", 100000), "1 0 obj << /Type /Pages /Kids [1 0 R] >>"} {
		if _, err := parsePDFText(t.Context(), []byte(s)); err == nil && s[0] != '1' {
			t.Errorf("%.20q read as a PDF", s)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := parsePDFText(ctx, testPDF("", "<< /Type /Page >>")); err == nil {
		t.Error("a stopped read went on")
	}
}

// TestPDFTextManyObjects: the time to read a file goes with its size, not
// with its size times its objects, and a stopped read ends at once.
func TestPDFTextManyObjects(t *testing.T) {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] >>", "<< /Type /Page /Contents 4 0 R >>",
		pdfStream("", "BT /F 10 Tf (needle) Tj ET")}
	for range 20000 {
		objs = append(objs, pdfStream("", strings.Repeat("x", 2000)))
	}
	data := testPDF("/Root 1 0 R", objs...)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if f := readPDF(stopped, data); len(f.objs) != 0 {
		t.Errorf("a stopped read took %d objects", len(f.objs))
	}
	// A fraction of a second; minutes when each object searches the rest of
	// the file.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	start := time.Now()
	doc, err := parsePDFText(ctx, data)
	if err != nil {
		t.Fatalf("%d MiB: %v", len(data)>>20, err)
	}
	t.Logf("%d MiB, %d objects: %v", len(data)>>20, len(objs), time.Since(start))
	if len(doc.Search("needle", false)) != 1 {
		t.Error("the text was not found")
	}

	// Updated files have a trailer for each update; the last one counts.
	old := testPDF("/Root 9 0 R", "<< /Type /Catalog /Pages 2 0 R >>")
	if f := readPDF(t.Context(), append(old, testPDF("/Root 1 0 R", objs[:4]...)...)); f.root != pdfRef(1) || len(f.objs) != 4 {
		t.Errorf("an updated file: root %v, %d objects", f.root, len(f.objs))
	}
}

func FuzzPDFText(f *testing.F) {
	f.Add([]byte("1 0 obj << /Type /Page /Contents 2 0 R >> endobj 2 0 obj << >> stream\nBT (x) Tj [(a) 3] TJ ET BI EI\nendstream"))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = parsePDFText(t.Context(), b) })
}
