package editorx

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const testNotebook = `{
 "cells": [
  {
   "cell_type": "markdown",
   "attachments": {"a.png": {"image/png": "QUJD"}},
   "metadata": {"z": 1, "a": "<b>"},
   "source": ["# 题\n", "x"]
  },
  {
   "cell_type": "code",
   "execution_count": 3,
   "metadata": {},
   "outputs": [
    {"data": {"application/vnd.x+json": {"b": 1, "a": [2]}, "text/plain": "x"}, "metadata": {"k": 1}, "output_type": "display_data"}
   ],
   "source": "1 < 2"
  }
 ],
 "metadata": {"kernelspec": {"name": "python3"}},
 "nbformat": 4,
 "nbformat_minor": 4
}
`

func TestNotebookKeepsWhatItDoesNotEdit(t *testing.T) {
	nb, err := ParseNotebook("\uFEFF" + testNotebook)
	if err != nil {
		t.Fatal(err)
	}
	same := func(a, b string) bool {
		var x, y any
		if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
			return false
		}
		p, _ := json.Marshal(x)
		q, _ := json.Marshal(y)
		return string(p) == string(q)
	}
	out := nb.Text()
	if !same(out, testNotebook) {
		t.Fatalf("opening and saving changed the notebook:\n%s", out)
	}
	if strings.Index(out, `"z"`) > strings.Index(out, `"a": "<b>"`) || strings.Contains(out, `"id"`) {
		t.Errorf("fields reordered, escaped or added:\n%s", out)
	}
	nb.Cells[0].Source = "新"
	nb.Cells[1].ClearOutputs()
	nb.Cells[1].AddStream("stdout", "a\n")
	nb.Cells[1].AddStream("stdout", "b")
	nb.Cells[1].Count = 4
	c := nb.Insert(2, "code")
	back, err := ParseNotebook(nb.Text())
	if err != nil {
		t.Fatal(err)
	}
	if back.Cells[0].Source != "新" || !strings.Contains(nb.Text(), "attachments") || back.Cells[1].Count != 4 ||
		len(back.Cells[1].Outputs) != 1 || back.Cells[1].Outputs[0].Text != "a\nb" || len(back.Cells) != 3 {
		t.Errorf("edits lost:\n%s", nb.Text())
	}
	if strings.Contains(nb.Text(), `"id"`) {
		t.Error("a 4.4 notebook got cell ids")
	}
	nb.Move(nb.Index(c.Key), -2)
	if nb.Cells[0] != c {
		t.Error("move")
	}
	gone := nb.Delete(0)
	nb.Restore(1, gone)
	if nb.Cells[1] != c {
		t.Error("restore")
	}
	for len(nb.Cells) > 1 {
		nb.Delete(0)
	}
	if nb.Delete(0); len(nb.Cells) != 1 || nb.Cells[0].Type != "code" {
		t.Error("the last cell's place is not an empty one")
	}
	for _, bad := range []string{"[]", "{}", `{"nbformat":4}`, `{"nbformat":3,"worksheets":[]}`, `{"nbformat":4,"cells":{}}`, "{"} {
		if _, err := ParseNotebook(bad); err == nil {
			t.Errorf("%s opened as a notebook", bad)
		}
	}
}

func TestNotebookOutputCaps(t *testing.T) {
	c := &NotebookCell{Type: "code"}
	for range 40 {
		c.AddStream("stdout", strings.Repeat("x", 100<<10))
	}
	if !c.Clipped || len(c.Outputs[0].Text) > maxCellStream {
		t.Errorf("kept %d bytes, clipped %v", len(c.Outputs[0].Text), c.Clipped)
	}
	if got := TerminalText("\x1b[31mred\x1b[0m\n10%\r50%\r100%\r\nx"); got != "red\n100%\nx" {
		t.Errorf("TerminalText: %q", got)
	}
}

// TestNotebookKeysAreNew: a notebook read again shares no key with the one
// before, whose cells may still be running.
func TestNotebookKeysAreNew(t *testing.T) {
	const text = `{"cells": [{"cell_type": "code", "source": "1", "metadata": {}, "outputs": []}], "metadata": {}, "nbformat": 4, "nbformat_minor": 4}`
	a, err := ParseNotebook(text)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ParseNotebook(text)
	if b.Index(a.Cells[0].Key) >= 0 || a.Index(b.Cells[0].Key) >= 0 || a.Insert(1, "code").Key == b.Cells[0].Key {
		t.Error("two cells share a key")
	}
}

func TestKernel(t *testing.T) {
	dir := t.TempDir()
	py, ok := FindPython(dir, dir)
	if !ok {
		t.Skip("no Python on this computer")
	}
	events := make(chan KernelEvent, 1000)
	k, err := StartKernel(py, dir, func(ev KernelEvent) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	until := func(kind string) (string, []KernelEvent) {
		t.Helper()
		var text strings.Builder
		var all []KernelEvent
		for {
			select {
			case ev := <-events:
				all = append(all, ev)
				text.WriteString(ev.Text + string(ev.Output))
				if ev.Type == kind {
					return text.String(), all
				}
				if ev.Type == "dead" {
					t.Fatalf("Python ended: %s", ev.Text)
				}
			case <-time.After(60 * time.Second):
				t.Fatalf("no %s; got %+v", kind, all)
			}
		}
	}
	until("ready")
	run := func(code string) (string, KernelEvent) {
		t.Helper()
		if err := k.Run(7, code); err != nil {
			t.Fatal(err)
		}
		text, all := until("done")
		return text, all[len(all)-1]
	}
	if text, done := run("x = 41\nprint('你好')\nx + 1"); !strings.Contains(text, "你好\n") || !strings.Contains(text, `"42"`) || !done.OK || done.Count != 1 || done.Cell != 7 {
		t.Errorf("first cell: %q %+v", text, done)
	}
	if text, _ := run("print(x)"); text != "41\n" {
		t.Errorf("the variables did not stay: %q", text)
	}
	// What programs a cell starts print is the cell's, in its place.
	if text, _ := run("import subprocess, sys\nprint('a')\nsubprocess.call([sys.executable, '-c', 'print(\"b\")'])\nprint('c')\nNone"); strings.ReplaceAll(text, "\r", "") != "a\nb\nc\n" {
		t.Errorf("a program's output: %q", text)
	}
	if text, done := run("def f():\n  raise ValueError('坏')\nf()"); done.OK || !strings.Contains(text, "ValueError") || !strings.Contains(text, "raise ValueError") || strings.Contains(text, "alcove>") {
		t.Errorf("an error: %q %+v", text, done)
	}
	if _, done := run("import sys; sys.exit(3)"); done.OK {
		t.Error("exit counted as success")
	}
	if text, done := run("input()"); done.OK || !strings.Contains(text, "input()") {
		t.Errorf("input(): %q", text)
	}
	if text, _ := run("class H:\n  def _repr_html_(self): return '<b>x</b>'\nH()"); !strings.Contains(text, "text/html") {
		t.Errorf("rich output: %q", text)
	}
	// Stopping a cell keeps the variables.
	if err := k.Run(8, "import time\nprint('on', flush=True)\nwhile True: time.sleep(0.05)"); err != nil {
		t.Fatal(err)
	}
	until("stream")
	if err := k.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if _, all := until("done"); all[len(all)-1].OK {
		t.Error("a stopped cell counted as done")
	}
	if text, _ := run("print(x)"); text != "41\n" {
		t.Errorf("stopping lost the variables: %q", text)
	}
	if err := k.Run(9, "while True: pass"); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { k.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("a busy Python did not close")
	}
	if err := k.Run(1, "1"); err == nil {
		t.Error("a closed Python took a cell")
	}
}

func TestFindPythonPrefersTheProjects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	root := t.TempDir()
	if !slices.Equal(foldersUp(root, root+"/a/b"), []string{root + "/a/b", root + "/a", root}) {
		t.Errorf("folders: %v", foldersUp(root, root+"/a/b"))
	}
}
