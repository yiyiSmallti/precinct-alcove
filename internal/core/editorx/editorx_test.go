package editorx

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveLineEndingAndFinalNewline(t *testing.T) {
	if got := ResolveLineEnding("a\r\nb\r\n", "lf", false); got != "\r\n" {
		t.Fatalf("existing CRLF must be preserved, got %q", got)
	}
	if got := ResolveLineEnding("a\nb\n", "crlf", true); got != "\n" {
		t.Fatalf("existing LF must be preserved, got %q", got)
	}
	if got := ResolveLineEnding("single line", "auto", true); got != "\r\n" {
		t.Fatalf("windows auto new file = %q, want CRLF", got)
	}
	if got := ResolveLineEnding("single line", "auto", false); got != "\n" {
		t.Fatalf("unix auto new file = %q, want LF", got)
	}
	if got := ResolveLineEnding("single line", "crlf", false); got != "\r\n" {
		t.Fatalf("explicit crlf = %q", got)
	}

	if got := ApplyFinalNewline("hello", "\n"); got != "hello\n" {
		t.Fatalf("ApplyFinalNewline = %q", got)
	}
	if got := ApplyFinalNewline("hello\n", "\n"); got != "hello\n" {
		t.Fatalf("already terminated = %q", got)
	}
	if got := ApplyFinalNewline("\uFEFF", "\n"); got != "\uFEFF" {
		t.Fatalf("BOM-only file should not get newline, got %q", got)
	}
}

func TestFormatCode(t *testing.T) {
	dir := t.TempDir()
	goPath := filepath.Join(dir, "main.go")
	unformatted := "package main\nfunc   add(a int,b int)int{return a+b}\n"
	out, tool, changed, err := FormatCode(context.Background(), goPath, dir, unformatted, "")
	if err != nil {
		t.Fatalf("gofmt failed: %v", err)
	}
	if tool != "gofmt" || !changed || !strings.Contains(out, "func add(a int, b int) int") {
		t.Fatalf("unexpected gofmt result: tool=%q changed=%v out=%q", tool, changed, out)
	}

	// Syntax error should report error and preserve original text.
	badGo := "package main\nfunc broken(\n"
	out2, _, changed2, err2 := FormatCode(context.Background(), goPath, dir, badGo, "")
	if err2 == nil || changed2 || out2 != badGo {
		t.Fatalf("expected error preserving original text: changed=%v err=%v", changed2, err2)
	}

	// JSON formatting works via prettier/biome or built-in fallback.
	jsonPath := filepath.Join(dir, "data.json")
	jout, jtool, jchanged, jerr := FormatCode(context.Background(), jsonPath, dir, `{"b":1,"a":2}`, "")
	if jerr != nil || jtool == "" || !jchanged || !strings.Contains(jout, "\n") {
		t.Fatalf("json format failed: tool=%q changed=%v err=%v out=%q", jtool, jchanged, jerr, jout)
	}

	// Unknown extension is a clean no-op.
	uout, utool, uchanged, uerr := FormatCode(context.Background(), filepath.Join(dir, "foo.unknownext"), dir, "abc", "")
	if uerr != nil || utool != "" || uchanged || uout != "abc" {
		t.Fatalf("unknown ext should be no-op: tool=%q changed=%v err=%v", utool, uchanged, uerr)
	}
}

func TestOutlineDefinitionsReferences(t *testing.T) {
	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.go")
	srcA := `package demo

const Answer = 42

type Greeter struct{}

func (g *Greeter) SayHi(name string) string {
	return Helper(name)
}
`
	fileB := filepath.Join(dir, "b.go")
	srcB := `package demo

func Helper(s string) string {
	return "hi " + s
}
`
	if err := os.WriteFile(fileA, []byte(srcA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(srcB), 0o644); err != nil {
		t.Fatal(err)
	}

	syms := Outline(fileA, srcA)
	names := make([]string, 0, len(syms))
	for _, s := range syms {
		names = append(names, s.Kind+":"+s.Name)
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"const:Answer", "struct:Greeter", "method:SayHi"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in Go outline: %s", want, joined)
		}
	}

	// WordAt
	idx := strings.Index(srcA, "Helper")
	w, _, _ := WordAt(srcA, idx+2)
	if w != "Helper" {
		t.Fatalf("WordAt = %q, want Helper", w)
	}

	// Cross-file definition lookup
	defs := FindDefinitions(dir, fileA, srcA, "Helper")
	if len(defs) != 1 || filepath.Clean(defs[0].File) != filepath.Clean(fileB) || defs[0].Line != 3 {
		t.Fatalf("FindDefinitions(Helper) = %+v", defs)
	}

	// Cross-file references lookup
	refs := FindReferences(dir, fileA, srcA, "Helper", 50)
	if len(refs) != 2 {
		t.Fatalf("FindReferences(Helper) = %d, want 2: %+v", len(refs), refs)
	}

	// Markdown outline ignores headings inside fenced code blocks.
	md := "# Title\n\n```md\n## Ignored\n```\n\n## Real Section\n"
	mdSyms := Outline("doc.md", md)
	if len(mdSyms) != 2 || mdSyms[0].Name != "Title" || mdSyms[1].Name != "Real Section" {
		t.Fatalf("Markdown outline = %+v", mdSyms)
	}
}

func TestMarkdownToolbarActions(t *testing.T) {
	// Wrap and unwrap bold
	txt, s, e := ApplyMarkdownFormat("hello world", 6, 11, MDBold)
	if txt != "hello **world**" || txt[s:e] != "world" {
		t.Fatalf("bold wrap = %q [%d:%d]", txt, s, e)
	}
	txt2, s2, e2 := ApplyMarkdownFormat(txt, s, e, MDBold)
	if txt2 != "hello world" || txt2[s2:e2] != "world" {
		t.Fatalf("bold unwrap = %q [%d:%d]", txt2, s2, e2)
	}

	// Heading toggle & level switch
	h1, _, _ := ApplyMarkdownFormat("Intro\nBody", 0, 5, MDHeading1)
	if h1 != "# Intro\nBody" {
		t.Fatalf("h1 = %q", h1)
	}
	h2, _, _ := ApplyMarkdownFormat(h1, 0, 7, MDHeading2)
	if h2 != "## Intro\nBody" {
		t.Fatalf("h2 replace = %q", h2)
	}
	h0, _, _ := ApplyMarkdownFormat(h2, 0, 8, MDHeading2)
	if h0 != "Intro\nBody" {
		t.Fatalf("h2 toggle off = %q", h0)
	}
}

func TestCSVTableOperations(t *testing.T) {
	raw := "姓名,分数\r\n张三,98\r\n李四,8\r\n王五,100\r\n"
	if d := DetectCSVDelimiter("data.csv", raw); d != ',' {
		t.Fatalf("delimiter = %q, want ','", d)
	}
	if d := DetectCSVDelimiter("data.tsv", "a\tb\n1\t2\n"); d != '\t' {
		t.Fatalf("tsv delimiter = %q, want '\\t'", d)
	}

	tbl, err := ParseCSV(raw, ',')
	if err != nil {
		t.Fatal(err)
	}
	// Numeric sort ascending: 8 (row 2), 98 (row 1), 100 (row 3)
	sorted := tbl.FilterDataRows("", 1, true)
	if len(sorted) != 3 || sorted[0] != 2 || sorted[1] != 1 || sorted[2] != 3 {
		t.Fatalf("numeric sort = %v, want [2 1 3]", sorted)
	}
	// Filter
	filtered := tbl.FilterDataRows("李四", -1, true)
	if len(filtered) != 1 || filtered[0] != 2 {
		t.Fatalf("filter = %v, want [2]", filtered)
	}
	// Mutate & round-trip preserving CRLF
	tbl.SetCell(1, 1, "99")
	tbl.InsertRow(4)
	tbl.SetCell(4, 0, "赵六")
	tbl.SetCell(4, 1, "75")
	tbl.InsertCol(2, "等级")
	tbl.SetCell(1, 2, "A")
	out := tbl.Serialize()
	if !strings.Contains(out, "\r\n") || !strings.Contains(out, "姓名,分数,等级\r\n") || !strings.Contains(out, "赵六,75,") {
		t.Fatalf("serialized CSV unexpected: %q", out)
	}
}

func TestNotebookRoundTripAndPythonKernel(t *testing.T) {
	raw := `{
 "cells": [
  {
   "cell_type": "markdown",
   "id": "m1",
   "metadata": {"custom_flag": true},
   "source": ["# Hello\n"]
  },
  {
   "cell_type": "code",
   "id": "c1",
   "execution_count": null,
   "metadata": {},
   "outputs": [],
   "source": ["x = 21\n", "print('val:', x)\n", "x * 2"]
  }
 ],
 "metadata": {"kernelspec": {"name": "python3"}},
 "nbformat": 4,
 "nbformat_minor": 5,
 "unknown_top": "keep-me"
}`
	nb, err := ParseNotebook(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(nb.Cells) != 2 || nb.Cells[1].Source != "x = 21\nprint('val:', x)\nx * 2" {
		t.Fatalf("parsed cells unexpected: %+v", nb.Cells)
	}

	// Test cell mutations
	idx := nb.InsertCell(2, "code")
	nb.Cells[idx].Source = "x + 1"

	// Round-trip preserves unknown fields
	ser, err := nb.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ser, `"unknown_top": "keep-me"`) || !strings.Contains(ser, `"custom_flag": true`) {
		t.Fatalf("serialize dropped unknown fields: %s", ser)
	}

	// Execute against real local Python if installed
	if _, _, ok := FindPython(t.TempDir()); !ok {
		t.Skip("python not installed in environment")
	}
	k, err := NewPythonKernel(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c1, outs1, err := k.RunCell(ctx, nb.Cells[1].Source)
	if err != nil {
		t.Fatalf("RunCell 1: %v", err)
	}
	if c1 != 1 {
		t.Fatalf("execution_count = %d, want 1", c1)
	}
	var gotStdout, gotResult string
	for _, o := range outs1 {
		if o.OutputType == "stream" && o.Name == "stdout" {
			gotStdout += o.Text
		}
		if o.OutputType == "execute_result" {
			gotResult = o.Data["text/plain"]
		}
	}
	if !strings.Contains(gotStdout, "val: 21") || gotResult != "42" {
		t.Fatalf("cell 1 outputs unexpected: stdout=%q result=%q outs=%+v", gotStdout, gotResult, outs1)
	}

	// Second cell uses variable x from first cell (persistent kernel state!)
	c2, outs2, err := k.RunCell(ctx, "x + 1")
	if err != nil {
		t.Fatalf("RunCell 2: %v", err)
	}
	if c2 != 2 || len(outs2) != 1 || outs2[0].Data["text/plain"] != "22" {
		t.Fatalf("cell 2 persistent state failed: count=%d outs=%+v", c2, outs2)
	}

	// Restart clears state -> NameError
	k.Restart()
	_, outs3, err := k.RunCell(ctx, "x + 1")
	if err != nil {
		t.Fatalf("RunCell 3 after restart: %v", err)
	}
	if len(outs3) == 0 || outs3[0].OutputType != "error" || outs3[0].EName != "NameError" {
		t.Fatalf("expected NameError after restart, got %+v", outs3)
	}
}

func TestPDFSearchUncompressedAndFlate(t *testing.T) {
	// Build a minimal 2-page PDF: page 1 uncompressed Tj/TJ, page 2 FlateDecode + UTF-16BE hex string.
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write([]byte("BT /F1 12 Tf (Quarterly Revenue Report) Tj <FEFF0041006C0063006F00760065> Tj ET"))
	_ = zw.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	pdf.WriteString("1 0 obj\n<< /Type /Page /Contents 2 0 R >>\nendobj\n")
	pdf.WriteString("2 0 obj\n<< /Length 60 >>\nstream\nBT /F1 12 Tf (Hello Alcove ) Tj [(World) -20 ( Test)] TJ ET\nendstream\nendobj\n")
	pdf.WriteString("3 0 obj\n<< /Type /Page /Contents 4 0 R >>\nendobj\n")
	pdf.WriteString(fmt.Sprintf("4 0 obj\n<< /Filter /FlateDecode /Length %d >>\nstream\n", compressed.Len()))
	pdf.Write(compressed.Bytes())
	pdf.WriteString("\nendstream\nendobj\n%%EOF\n")

	matches := SearchPDFBytes(pdf.Bytes(), "alcove", false)
	if len(matches) != 2 {
		t.Fatalf("case-insensitive matches = %d, want 2: %+v", len(matches), matches)
	}
	if matches[0].Page != 1 || matches[1].Page != 2 {
		t.Fatalf("match pages = [%d, %d], want [1, 2]", matches[0].Page, matches[1].Page)
	}

	csMatches := SearchPDFBytes(pdf.Bytes(), "Quarterly", true)
	if len(csMatches) != 1 || csMatches[0].Page != 2 {
		t.Fatalf("FlateDecode match = %+v, want page 2", csMatches)
	}
	if none := SearchPDFBytes(pdf.Bytes(), "quarterly", true); len(none) != 0 {
		t.Fatalf("case-sensitive mismatch returned %+v", none)
	}
}
