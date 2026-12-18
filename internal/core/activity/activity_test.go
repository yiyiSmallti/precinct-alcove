package activity

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPreviewKeepsTheHeadOfTheReply(t *testing.T) {
	if got := Preview("  \n第一行\r\n\n第二行\n第三行\n第四行\n"); got != "第一行\n第二行\n第三行…" {
		t.Fatalf("%q", got)
	}
	if got := Preview("只有一行"); got != "只有一行" {
		t.Fatalf("%q", got)
	}
	if got := Preview("\n \n"); got != "" {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("字", 500)
	got := Preview(long)
	if utf8.RuneCountInString(got) != previewLineMax+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("one long line: %d runes", utf8.RuneCountInString(got))
	}
	got = Preview(strings.Repeat(strings.Repeat("a", 150)+"\n", 3))
	if n := utf8.RuneCountInString(strings.ReplaceAll(got, "\n", "")); n > previewTotalMax+1 {
		t.Fatalf("all lines: %d runes", n)
	}
}

func TestUnreadIsTheNewestLineOfAnUnreadTask(t *testing.T) {
	list := []Entry{
		{ID: "3", Workspace: "w", Task: "a"},
		{ID: "2", Workspace: "w", Task: "b"},
		{ID: "1", Workspace: "w", Task: "a"},
	}
	got := Unread(list, func(ws, task string) bool { return task == "a" })
	if fmt.Sprint(got) != "[true false false]" {
		t.Fatal(got)
	}
	if !Newest(list, list[0]) || Newest(list, list[2]) || !Newest(list, list[1]) {
		t.Fatal("newest")
	}
}

func TestStoreKeepsTheFeedAcrossARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "activity.json")
	s := &Store{Path: path}
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	for i := range Max + 5 {
		if _, err := s.Add(Entry{Workspace: "w", Task: fmt.Sprint(i), Outcome: Done, At: at.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := (&Store{Path: path}).List()
	if len(list) != Max || list[0].Task != fmt.Sprint(Max+4) || list[0].ID == "" {
		t.Fatalf("%d lines, first %+v", len(list), list[0])
	}
	if err := s.Remove(func(e Entry) bool { return e.Task != list[0].Task }); err != nil {
		t.Fatal(err)
	}
	if got, _ := (&Store{Path: path}).List(); len(got) != 1 || got[0].ID != list[0].ID {
		t.Fatal(got)
	}
	if err := s.Save(nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(); len(got) != 0 {
		t.Fatal(got)
	}
}
