package filepreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotebookPreviewE2E(t *testing.T) {
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	nbPath := filepath.Join(t.TempDir(), "analysis.ipynb")
	nb := `{"cells": [
	{"cell_type": "markdown", "metadata": {}, "source": ["# 数据分析\n", "\n", "**粗** <script>alert(1)</script> [x](javascript:alert(2)) ![图](a%20b.png)\n", "\n", "| a |\n", "|---|\n", "| 1 |\n"]},
	{"cell_type": "code", "execution_count": 3, "metadata": {}, "source": "print('<b>')", "outputs": [
		{"output_type": "stream", "name": "stdout", "text": ["\u001b[31m3\u001b[0m <i>\n"]},
		{"output_type": "display_data", "metadata": {}, "data": {"text/html": "<img src=x onerror=\"alert(3)\"><script>alert(4)</script>", "text/plain": "T"}},
		{"output_type": "display_data", "metadata": {}, "data": {"image/svg+xml": ["<svg onload='alert(5)'/>"]}},
		{"output_type": "display_data", "metadata": {}, "data": {"image/png": "\"><script>alert(6)</script>", "text/plain": "P"}}
	]}], "metadata": {}, "nbformat": 4, "nbformat_minor": 5}`
	if err := os.WriteFile(nbPath, []byte(nb), 0o644); err != nil {
		t.Fatal(err)
	}
	if meta := Inspect(nbPath); meta.Kind != KindNotebook || meta.KindLabel != "Jupyter 笔记本" {
		t.Fatalf("Inspect(.ipynb) = %+v", meta)
	}
	resp, body := httpGet(t, srv.URL(nbPath, false), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{"2 个单元", "<h1>数据分析</h1>", "<strong>粗</strong>", "<td>1</td>", "[3]", "print(&#39;&lt;b&gt;&#39;)", "3 &lt;i&gt;", `sandbox=""`, "/asset/a%20b.png", "data:image/svg+xml;base64,", "default-src 'none'"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	// Nothing of the notebook is markup of the page itself.
	for _, bad := range []string{"<script>alert", "onerror=\"", "javascript:", "\x1b", "<svg onload", "allow-scripts"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page has the notebook's own %q", bad)
		}
	}
}
