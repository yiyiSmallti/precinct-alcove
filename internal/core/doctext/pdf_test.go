package doctext

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
)

func flate(s string) string {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.String()
}

// pdfFile writes objects 1..n as a PDF, without the cross-reference table
// (which a reader of damaged files cannot count on anyway).
func pdfFile(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	for i, o := range objs {
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	b.WriteString("trailer\n<< /Root 1 0 R >>\n%%EOF\n")
	return b.Bytes()
}

func streamObj(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

func TestSimplePDF(t *testing.T) {
	page1 := "BT /F1 12 Tf 72 700 Td (Hello \\(world\\)) Tj 0 -14 Td [(Sec) 10 (ond) -300 (line)] TJ ET"
	page2 := "BT /F1 12 Tf 72 700 Td (Caf\\351 page two) Tj ET"
	data := pdfFile(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R 3 0 R] /Count 2 /Resources << /Font << /F1 5 0 R >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		streamObj("/Filter /FlateDecode", flate(page1)),
		streamObj("", page2),
	)
	got, err := PDF(data, 10000)
	if err != nil {
		t.Fatal(err)
	}
	want := "Hello (world)\nSecond line\n\nCafé page two"
	if got != want {
		t.Fatalf("%q", got)
	}
	if short, _ := PDF(data, 5); short != "Hello" {
		t.Fatalf("%q", short)
	}
}

func TestCompositeFontWithToUnicodeInObjectStream(t *testing.T) {
	cmap := `/CIDInit /ProcSet findresource begin 12 dict begin begincmap
1 begincodespacerange <0000> <FFFF> endcodespacerange
2 beginbfchar <0001> <4F60> <0002> <597D> endbfchar
1 beginbfrange <0010> <0012> <0041> endbfrange
1 beginbfrange <0020> <0021> [<4E16> <754C>] endbfrange
endcmap end end`
	content := "BT /C0 10 Tf <00010002> Tj T* <001000110012> Tj T* <00200021> Tj ET"
	// The page and font live in an object stream.
	inner := "<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /C0 5 0 R >> >> >> << /Type /Font /Subtype /Type0 /ToUnicode 6 0 R >>"
	header := fmt.Sprintf("3 0 5 %d ", len("<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /C0 5 0 R >> >> >> "))
	objstm := header + inner
	data := pdfFile(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"null",
		streamObj("/Filter /FlateDecode", flate(content)),
		"null",
		streamObj("/Filter /FlateDecode", flate(cmap)),
		streamObj(fmt.Sprintf("/Type /ObjStm /N 2 /First %d /Filter /FlateDecode", len(header)), flate(objstm)),
	)
	// null placeholders are where the object stream's objects would be
	// numbered in a real file; drop them so the stream supplies them.
	data = bytes.Replace(data, []byte("3 0 obj\nnull\nendobj\n"), nil, 1)
	data = bytes.Replace(data, []byte("5 0 obj\nnull\nendobj\n"), nil, 1)
	got, err := PDF(data, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if got != "你好\nABC\n世界" {
		t.Fatalf("%q", got)
	}
}

func TestEncryptedAndNotPDF(t *testing.T) {
	data := pdfFile("<< /Type /Catalog >>")
	data = bytes.Replace(data, []byte("<< /Root 1 0 R >>"), []byte("<< /Root 1 0 R /Encrypt 9 0 R >>"), 1)
	if _, err := PDF(data, 100); err != ErrEncrypted {
		t.Fatal(err)
	}
	if _, err := PDF([]byte("hello"), 100); err != ErrNotPDF {
		t.Fatal(err)
	}
}

// Whatever bytes come, the reader ends without panicking.
func TestDamagedPDFs(t *testing.T) {
	base := pdfFile(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		streamObj("/Filter /FlateDecode", flate("BT (x) Tj ET")),
	)
	for cut := 0; cut < len(base); cut += 3 {
		_, _ = PDF(base[:cut], 100)
		broken := append([]byte{}, base...)
		broken[cut] ^= 0x5a
		_, _ = PDF(broken, 100)
	}
	loop := pdfFile("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [2 0 R] >>")
	if got, err := PDF(loop, 100); err != nil || got != "" {
		t.Fatal(got, err)
	}
	if got, _ := PDF(base, 100); !strings.Contains(got, "x") {
		t.Fatalf("%q", got)
	}
}

func TestWordsPlacedOneByOne(t *testing.T) {
	page := "q 1 0 0 -1 0 800 cm BT 1 0 0 1 10 20 Tm (One) Tj ET BT 1 0 0 1 40 20 Tm (line.) Tj ET BT 1 0 0 1 10 40 Tm (Next) Tj ET Q"
	got, err := PDF(pdfFile("<< /Type /Page /Contents 2 0 R /Resources << >> >>", streamObj("", page)), 1000)
	if err != nil || got != "One line.\nNext" {
		t.Fatalf("%q %v", got, err)
	}
	if got := tidy("使 \u2f64 软 件 ok 好"); got != "使用软件 ok 好" {
		t.Fatalf("%q", got)
	}
}
