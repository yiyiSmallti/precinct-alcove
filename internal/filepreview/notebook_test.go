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

	dir := t.TempDir()
	nbPath := filepath.Join(dir, "analysis.ipynb")
	nbJSON := `{
  "cells": [
    {"cell_type": "markdown", "id": "m1", "metadata": {}, "source": ["# 数据分析\n"]},
    {"cell_type": "code", "id": "c1", "execution_count": 3, "metadata": {}, "source": ["print(1 + 2)\n"], "outputs": [
      {"output_type": "stream", "name": "stdout", "text": ["3\n"]}
    ]}
  ],
  "metadata": {},
  "nbformat": 4,
  "nbformat_minor": 5
}`
	if err := os.WriteFile(nbPath, []byte(nbJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	meta := Inspect(nbPath)
	if meta.Kind != KindNotebook || meta.KindLabel != "Jupyter 笔记本" {
		t.Fatalf("Inspect(.ipynb) = %+v", meta)
	}

	resp, body := httpGet(t, srv.URL(nbPath, false), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{"Jupyter 笔记本", "2 个单元", "数据分析", "In [3]", "print(1 + 2)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("notebook preview missing %q", want)
		}
	}
}
