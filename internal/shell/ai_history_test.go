package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
)

func TestAIHistorySidebar(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "projects", "example")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "session.jsonl")
	log := `{"type":"user","message":{"content":"检查猫粮"}}
{"type":"assistant","message":{"content":"已确认库存"}}`
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	s.history.scanner = &aivault.Scanner{Home: home, DataDir: s.App.Layout.Root}
	s.agents.report = &agents.Report{}
	tt.Frame()
	boardClick(t, tt, "历史")
	wait := func() { until(t, tt, s, func() bool { return !s.history.busy && !s.history.searching }); tt.Frame() }
	wait()
	if frontTitle(t, s, v) != "历史" || !tt.HasText("检查猫粮") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "搜索历史")
	tt.Type("库存")
	tt.Frame()
	wait()
	boardClick(t, tt, "预览历史 · 检查猫粮")
	tt.Frame()
	if !tt.HasText("已确认库存") || !tt.HasText("终端恢复") || !tt.HasText("对话恢复") {
		t.Fatal(tt.Texts())
	}
	boardClick(t, tt, "移除记录")
	boardClick(t, tt, "取消")
	if s.history.selected == nil {
		t.Fatal("cancel removed history")
	}
	boardClick(t, tt, "移除记录")
	boardClick(t, tt, "确认移除")
	wait()
	if len(s.history.hits) != 0 || len(s.history.sessions) != 0 {
		t.Fatal("still shown")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != log {
		t.Fatal("source changed")
	}
}

// TestAIHistoryWindowResized: the pane goes between the column and over the
// page as the window's width changes, with its rows, and a long history draws
// only those in sight.
func TestAIHistoryWindowResized(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	h := &s.history
	s.mu.Lock()
	h.scanner = &aivault.Scanner{Home: t.TempDir(), DataDir: s.App.Layout.Root}
	s.openHistory(v)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !h.busy && !h.searching })
	s.mu.Lock()
	for i := range 100 {
		h.hits = append(h.hits, aivault.Hit{Message: -1, Session: aivault.Session{Agent: "codex", ID: fmt.Sprint(i), Title: fmt.Sprintf("会话 %d 号", i)}})
	}
	s.mu.Unlock()
	for _, w := range []int{1280, 1000, 1280} {
		tt.SetSize(w, 860)
		tt.Frame()
		s.mu.Lock()
		s.sideOf(v).float = true // a narrow window shows it once asked for
		s.mu.Unlock()
		tt.Frame()
		if !tt.HasText("会话 0 号") || tt.HasText("会话 39 号") {
			t.Fatalf("at %d wide: %v", w, tt.Texts())
		}
	}
}

func TestAIHistoryHandoff(t *testing.T) {
	s, tt := newShell(t)
	dir := t.TempDir()
	v := taskPage(t, s, dir)
	row := aivault.Session{Agent: "codex", ID: "abc", Dir: dir, Title: "检查", Messages: []aivault.Message{{User: true, Text: "查看进度"}, {Text: "已完成一半"}}}
	s.mu.Lock()
	v.draft = "保留草稿"
	s.historyDraft(v, row, "index")
	if v.draft != "保留草稿" || s.history.problem == "" {
		s.mu.Unlock()
		t.Fatal("draft overwritten")
	}
	s.continueHistory(row, dir, "", "index")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.history.busy })
	s.mu.Lock()
	defer s.mu.Unlock()
	target := s.pageView()
	if target == nil || target.draftRuntime != "index" || !strings.Contains(target.draft, "已完成一半") || !strings.Contains(target.draft, "查看进度") || len(target.tasks) != 0 || s.history.problem != "" {
		t.Fatalf("handoff failed: %s", s.history.problem)
	}
}
