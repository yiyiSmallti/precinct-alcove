package termmarks

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func rows(s Set, text string) string {
	var out []string
	for _, r := range s.Find(text) {
		out = append(out, text[r.Start:r.End])
	}
	return strings.Join(out, "|")
}

func TestMarksKeepNoCommandText(t *testing.T) {
	var b Book
	b.Add("$ deploy --token hunter2", false)
	b.Add("$ ls", false)
	set, v := b.Set()
	raw, _ := json.Marshal(set)
	for _, held := range []string{fmt.Sprintf("%+v", &b), string(raw)} {
		if strings.Contains(held, "hunter2") || strings.Contains(held, "deploy") {
			t.Fatal("the command's text was kept:", held)
		}
	}
	screen := "$ deploy --token hunter2\ndone\n$ ls\na $ lst\n$ "
	if got := rows(set, screen); got != "$ ls|$ deploy --token hunter2" {
		t.Fatalf("got %q", got)
	}
	// Once the terminal no longer holds it, nothing brings it back.
	if got := rows(set, "done\n$ ls\n"); got != "$ ls" {
		t.Fatalf("got %q", got)
	}
	b.Clear()
	if set, after := b.Set(); len(set.Marks) != 0 || after == v {
		t.Fatal("marks survived the clear")
	}
}

func TestMarksBounded(t *testing.T) {
	var b Book
	for i := range maxMarks + 10 {
		b.Add(fmt.Sprint("$ echo ", i), false)
	}
	set, _ := b.Set()
	if len(set.Marks) != maxMarks || rows(set, "$ echo 3\n$ echo 10") != "$ echo 10" {
		t.Fatal(len(set.Marks))
	}
	b.Add("$ "+strings.Repeat("x", maxLine), false)
	if again, _ := b.Set(); len(again.Marks) != maxMarks || again.Marks[maxMarks-1] != set.Marks[maxMarks-1] {
		t.Fatal("an endless row was marked")
	}
}

func TestMarksFromNotifications(t *testing.T) {
	var b Book
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	if b.Notify("Build", "done") {
		t.Fatal("took a program's own notification")
	}
	for _, n := range [][2]string{{TitleCommand, enc("foreach ($a in 1) {\n  $a }")}, {TitleHistory, enc("  12  git status\n")},
		{TitleHistory, enc("  13* make\n")}, {TitleHistory, enc("")}, {TitleCommand, "%"}} {
		if !b.Notify(n[0], n[1]) {
			t.Fatal("left", n)
		}
	}
	set, _ := b.Set()
	// Output that repeats a command has no prompt before it, and the tail
	// of a longer word is not the command.
	screen := "PS C:\\> foreach ($a in 1) {\n>>   $a }\n1\nme@pc MINGW64 ~\n$ git status\ngit status\n$ remake\n$ make\n"
	if got := rows(set, screen); got != "$ make|$ git status|>>   $a }" {
		t.Fatalf("got %q", got)
	}
}

func TestScannerChunks(t *testing.T) {
	data := "x\x1b]133;A\x07$ first\r\n\x1b]133;C\x07out\x1b[3J\x1b]133;D;0\x07$ second\r\n\x1b]133;C;foo=1\x1b\\end\x1bc\x1b[2J"
	for chunk := 1; chunk <= len(data); chunk++ {
		var scan Scanner
		got := ""
		for i := 0; i < len(data); {
			n, started, cleared := scan.Next([]byte(data[i:min(len(data), i+chunk)]))
			if cleared {
				got += "c"
			}
			if started {
				got += "s"
			}
			i += n
		}
		if got != "scsc" {
			t.Fatalf("chunk %d got %q", chunk, got)
		}
	}
}
