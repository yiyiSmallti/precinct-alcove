package filepreview

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func httpGet(t *testing.T, u string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func makeZip(t *testing.T, dst string, files map[string][]byte) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServerE2EAllFileTypesAndSecurity(t *testing.T) {
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "secret-outside.txt")
	_ = os.WriteFile(outside, []byte("TOP_SECRET"), 0o644)
	defer os.Remove(outside)

	// 1. Markdown + relative asset + path traversal block
	imgData := []byte("\x89PNG\r\n\x1a\nfake-png-bytes")
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), imgData, 0o644); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(dir, "readme.md")
	if err := os.WriteFile(mdPath, []byte("# 标题\n\n![图](pic.png)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mdURL := srv.URL(mdPath, true)
	resp, body := httpGet(t, mdURL, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `class="dark"`) || !strings.Contains(body, "renderMD") {
		t.Fatalf("markdown preview failed: status=%d", resp.StatusCode)
	}
	baseNoQuery, _, _ := strings.Cut(mdURL, "?")
	resp, assetBody := httpGet(t, baseNoQuery+"/asset/pic.png", nil)
	if resp.StatusCode != 200 || assetBody != string(imgData) {
		t.Fatalf("markdown relative asset failed: status=%d len=%d", resp.StatusCode, len(assetBody))
	}
	resp, _ = httpGet(t, baseNoQuery+"/asset/..%2Fsecret-outside.txt", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for path traversal, got %d", resp.StatusCode)
	}
	// Wrong capability token must return 404
	badTokenURL := strings.Replace(baseNoQuery, srv.token, strings.Repeat("0", len(srv.token)), 1)
	resp, _ = httpGet(t, badTokenURL, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong token, got %d", resp.StatusCode)
	}

	// 2. PDF direct stream + Range support
	pdfPath := filepath.Join(dir, "doc.pdf")
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfURL := srv.URL(pdfPath, false)
	resp, pdfBody := httpGet(t, pdfURL, map[string]string{"Range": "bytes=0-7"})
	if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Type") != "application/pdf" || pdfBody != "%PDF-1.4" {
		t.Fatalf("pdf range failed: status=%d ct=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), pdfBody)
	}

	// 3. Image viewer + raw
	imgURL := srv.URL(filepath.Join(dir, "pic.png"), false)
	resp, body = httpGet(t, imgURL, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `id="img"`) {
		t.Fatalf("image preview failed: status=%d", resp.StatusCode)
	}

	// 4. JSON, CSV, HTML, Go code, unknown UTF-8 text, binary
	jsonPath := filepath.Join(dir, "data.json")
	_ = os.WriteFile(jsonPath, []byte(`{"name":"alcove","items":[1,2,3]}`), 0o644)
	resp, body = httpGet(t, srv.URL(jsonPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "treeView") {
		t.Fatalf("json preview failed: status=%d", resp.StatusCode)
	}

	csvPath := filepath.Join(dir, "sheet.csv")
	_ = os.WriteFile(csvPath, []byte("姓名,分数\n张三,98\n李四,87\n"), 0o644)
	resp, body = httpGet(t, srv.URL(csvPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "张三") || !strings.Contains(body, "表格") {
		t.Fatalf("csv preview failed: status=%d", resp.StatusCode)
	}

	htmlPath := filepath.Join(dir, "page.html")
	_ = os.WriteFile(htmlPath, []byte("<h1>Hello</h1>"), 0o644)
	resp, body = httpGet(t, srv.URL(htmlPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `sandbox="allow-scripts allow-forms"`) {
		t.Fatalf("html preview failed: status=%d", resp.StatusCode)
	}

	codePath := filepath.Join(dir, "main.go")
	_ = os.WriteFile(codePath, []byte("package main\nfunc main() {}\n"), 0o644)
	resp, body = httpGet(t, srv.URL(codePath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Go") || !strings.Contains(body, "codeTbl") {
		t.Fatalf("go preview failed: status=%d", resp.StatusCode)
	}

	plainPath := filepath.Join(dir, "NOTES")
	_ = os.WriteFile(plainPath, []byte("plain utf-8 text without extension"), 0o644)
	if m := Inspect(plainPath); m.Kind != KindCode {
		t.Fatalf("expected unknown UTF-8 file to classify as KindCode, got %q", m.Kind)
	}

	binPath := filepath.Join(dir, "blob.bin")
	_ = os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0xff, 0xfe}, 0o644)
	resp, body = httpGet(t, srv.URL(binPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "暂不支持直接预览") {
		t.Fatalf("binary fallback failed: status=%d", resp.StatusCode)
	}

	// 5. DOCX with heading, paragraph, table, and embedded media
	docxPath := filepath.Join(dir, "report.docx")
	makeZip(t, docxPath, map[string][]byte{
		"word/_rels/document.xml.rels": []byte(`<Relationships><Relationship Id="rId1" Target="media/logo.png"/></Relationships>`),
		"word/media/logo.png":          imgData,
		"word/document.xml": []byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body>
			<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>季度总结</w:t></w:r></w:p>
			<w:p><w:r><w:rPr><w:b/></w:rPr><w:t>关键结论</w:t></w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:p>
			<w:tbl><w:tr><w:tc><w:p><w:r><w:t>指标</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>数值</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
		</w:body></w:document>`),
	})
	docxURL := srv.URL(docxPath, false)
	resp, body = httpGet(t, docxURL, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "<h1>季度总结</h1>") || !strings.Contains(body, "<strong>关键结论</strong>") || !strings.Contains(body, "指标") {
		t.Fatalf("docx preview failed: status=%d", resp.StatusCode)
	}
	docxBase, _, _ := strings.Cut(docxURL, "?")
	resp, mediaBody := httpGet(t, docxBase+"/office-media/media/logo.png", nil)
	if resp.StatusCode != 200 || mediaBody != string(imgData) {
		t.Fatalf("docx embedded media failed: status=%d", resp.StatusCode)
	}

	// 6. XLSX with sharedStrings
	xlsxPath := filepath.Join(dir, "budget.xlsx")
	makeZip(t, xlsxPath, map[string][]byte{
		"xl/workbook.xml":            []byte(`<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="预算" r:id="rId1"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`),
		"xl/sharedStrings.xml":       []byte(`<sst><si><t>项目</t></si><si><t>研发</t></si></sst>`),
		"xl/worksheets/sheet1.xml":   []byte(`<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="inlineStr"><is><t>金额</t></is></c></row><row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2"><v>5000</v></c></row></sheetData></worksheet>`),
	})
	resp, body = httpGet(t, srv.URL(xlsxPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "预算") || !strings.Contains(body, "研发") || !strings.Contains(body, "5000") {
		t.Fatalf("xlsx preview failed: status=%d", resp.StatusCode)
	}

	// 7. PPTX
	pptxPath := filepath.Join(dir, "deck.pptx")
	makeZip(t, pptxPath, map[string][]byte{
		"ppt/slides/slide1.xml": []byte(`<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:p><a:r><a:t>产品路线图</a:t></a:r></a:p><a:p><a:r><a:t>Q4 里程碑</a:t></a:r></a:p></p:sld>`),
	})
	resp, body = httpGet(t, srv.URL(pptxPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "产品路线图") || !strings.Contains(body, "Q4 里程碑") {
		t.Fatalf("pptx preview failed: status=%d", resp.StatusCode)
	}

	// 8. ZIP archive listing
	zipPath := filepath.Join(dir, "bundle.zip")
	makeZip(t, zipPath, map[string][]byte{
		"a/hello.txt": []byte("hello"),
		"b/world.go":  []byte("package b"),
	})
	resp, body = httpGet(t, srv.URL(zipPath, false), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "a/hello.txt") || !strings.Contains(body, "b/world.go") {
		t.Fatalf("zip preview failed: status=%d", resp.StatusCode)
	}
}
