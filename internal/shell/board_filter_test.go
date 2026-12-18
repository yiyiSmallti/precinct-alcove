package shell

import (
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func groupIndex(key string) int {
	for i, g := range taskGroups {
		if g.key == key {
			return i
		}
	}
	panic(key)
}

// Within a dimension any value lets a row through; across dimensions each
// one with a pick has to.
func TestBoardFilterCombines(t *testing.T) {
	rows := []taskRow{
		{key: "a", ws: "w1", botName: "Index", group: groupIndex("run"), device: "here"},
		{key: "b", ws: "w2", botName: "Mason", group: groupIndex("wait"), device: "here"},
		{key: "c", ws: "w2", botName: "Index", group: groupIndex("done"), device: "far"},
		{key: "d", ws: "w3", botName: "Mason", group: groupIndex("run"), term: true, device: "far"},
	}
	pass := func(f boardFilters) []string {
		var out []string
		for _, r := range rows {
			if f.passes(r) {
				out = append(out, r.key)
			}
		}
		return out
	}
	for _, tc := range []struct {
		name string
		f    boardFilters
		want []string
	}{
		{"none", boardFilters{}, []string{"a", "b", "c", "d"}},
		{"folders or", boardFilters{WS: []string{"w1", "w3"}}, []string{"a", "d"}},
		{"states or", boardFilters{States: []string{"wait", "done"}}, []string{"b", "c"}},
		{"terminal state", boardFilters{States: []string{panelFilterTerminal}}, []string{"d"}},
		{"folder and bot", boardFilters{WS: []string{"w2", "w3"}, Bots: []string{"Mason"}}, []string{"b", "d"}},
		{"state and device", boardFilters{States: []string{"run", "done"}, Devices: []string{"far"}}, []string{"c", "d"}},
		{"no PR", boardFilters{PRs: []string{prNone}}, []string{"a", "b", "c", "d"}},
		{"merged excludes all", boardFilters{PRs: []string{prMerged}}, nil},
	} {
		if got := pass(tc.f); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	f := boardFilters{}
	toggleValue(&f.Bots, "Index")
	toggleValue(&f.States, "run")
	toggleValue(&f.States, "done")
	if f.count() != 3 {
		t.Fatalf("count = %d", f.count())
	}
	toggleValue(&f.States, "run")
	if !slices.Equal(f.States, []string{"done"}) || f.count() != 2 {
		t.Fatalf("toggle off: %+v", f)
	}
}

func TestBoardFilterPRStates(t *testing.T) {
	fail := []forge.Check{{Name: "ci", State: "failure"}, {Name: "lint", State: "success"}}
	for _, tc := range []struct {
		name string
		pr   *forge.PR
		want string
	}{
		{"none", nil, prNone},
		{"merged", &forge.PR{State: "merged", Checks: fail}, prMerged},
		{"closed", &forge.PR{State: "closed", Draft: true}, prClosed},
		{"draft", &forge.PR{State: "open", Draft: true, Checks: fail}, prDraft},
		{"failing", &forge.PR{State: "open", Review: "approved", Checks: fail}, prFailing},
		{"approved", &forge.PR{State: "open", Review: "approved", Checks: []forge.Check{{State: "success"}}}, prApproved},
		{"pending checks", &forge.PR{State: "open", Checks: []forge.Check{{State: "pending"}}}, prReview},
		{"changes asked", &forge.PR{State: "open", Review: "changes_requested"}, prReview},
	} {
		if got := prFilter(tc.pr); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if (taskRow{}).prKey() != prNone {
		t.Fatal("a row with no session has a PR")
	}
}

// What is picked comes back after a restart, kept apart per device shown.
func TestBoardFilterRemembered(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	want := boardFilters{States: []string{"wait"}, PRs: []string{prFailing, prDraft}}
	s.setBoardFilters(want)

	// A restart: the window's state is new, the file is what is left.
	restart := func() *Shell {
		s.boardSel, s.boardSelFor, s.remote.activeID = boardFilters{}, "", ""
		return s
	}
	again := restart()
	again.syncBoardFilters()
	if !slices.Equal(again.boardSel.States, want.States) || !slices.Equal(again.boardSel.PRs, want.PRs) {
		t.Fatalf("not remembered: %+v", again.boardSel)
	}
	// Another device shown has its own filter, and coming back restores ours.
	again.remote.activeID = "peer"
	again.syncBoardFilters()
	if again.boardSel.active() {
		t.Fatalf("remote host took the local filter: %+v", again.boardSel)
	}
	again.setBoardFilters(boardFilters{Bots: []string{"Mason"}})
	again.remote.activeID = ""
	again.syncBoardFilters()
	if !slices.Equal(again.boardSel.PRs, want.PRs) || len(again.boardSel.Bots) != 0 {
		t.Fatalf("local filter lost: %+v", again.boardSel)
	}
	again.clearBoardFilters()
	third := restart()
	third.syncBoardFilters()
	if third.boardSel.active() {
		t.Fatalf("cleared filter came back: %+v", third.boardSel)
	}
	third.remote.activeID = "peer"
	third.syncBoardFilters()
	if !slices.Equal(third.boardSel.Bots, []string{"Mason"}) {
		t.Fatalf("remote filter lost: %+v", third.boardSel)
	}
}

// The head says how many rows of how many the filter lets through, the
// button how many values are picked; 清除筛选 brings all back.
func TestBoardFilterCountsResults(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-1", Title: "整理发布说明"})
	tk := s.addTask(v, tasks.Task{ID: "chat-2", Title: "修复登录跳转"})
	tk.pr.pr = &forge.PR{Number: 9, State: "open", Checks: []forge.Check{{Name: "ci", State: "failure"}}}
	s.addTask(v, tasks.Task{ID: "chat-3", Title: "补充单元测试"})
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText("显示 3 / 3 个任务") {
		t.Fatalf("count shown without a filter: %v", tt.Texts())
	}
	boardClick(t, tt, "筛选看板")
	boardClick(t, tt, "检查失败 1")
	if !tt.HasText("显示 1 / 3 个任务") || !tt.HasText("已选 1 项") || !tt.HasText("任务：修复登录跳转") || tt.HasText("任务：整理发布说明") {
		t.Fatalf("PR filter: %v", tt.Texts())
	}
	boardClick(t, tt, "筛选看板")
	boardClick(t, tt, "没有 PR 2")
	if !tt.HasText("显示 3 / 3 个任务") || !tt.HasText("已选 2 项") {
		t.Fatalf("two PR states: %v", tt.Texts())
	}
	s.mu.Lock()
	n := s.boardSel.count()
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("picked = %d", n)
	}
	boardClick(t, tt, "筛选看板")
	boardClick(t, tt, "清除筛选")
	if tt.HasText("显示 3 / 3 个任务") || tt.HasText("已选 2 项") || !tt.HasText("任务：整理发布说明") {
		t.Fatalf("cleared: %v", tt.Texts())
	}
}

// A card runs where its hands are; the rest on the device shown. The tag
// and the device filter only show once there is more than one.
func TestBoardFilterDevices(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots.board = []app.BoardItem{{Card: board.Card{ID: "c1", Title: "x", Hand: &board.Hand{Device: "dev-far", DeviceName: "工作站", State: board.HandOpen}}}}
	rows := []taskRow{{key: "t:w/1"}, {key: "b:c1", id: "c1"}, {key: "b:c2", id: "c2"}}
	s.markRowDevices(rows)
	here := s.hereDevice()
	if rows[0].device != here || rows[0].deviceName != "本机" || rows[2].device != here {
		t.Fatalf("local rows: %+v", rows)
	}
	if rows[1].device != "dev-far" || rows[1].deviceName != "工作站" {
		t.Fatalf("card on another device: %+v", rows[1])
	}
	if !boardDevices(rows) || boardDevices(rows[:1]) {
		t.Fatal("boardDevices")
	}
	got := 0
	for _, r := range rows {
		if (boardFilters{Devices: []string{"dev-far"}}).passes(r) {
			got++
		}
	}
	if got != 1 {
		t.Fatalf("device filter passed %d", got)
	}
}
