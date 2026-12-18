package shell

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/activity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// replayFeedTurn plays the events package's recorded turn as task sid's.
func replayFeedTurn(t *testing.T, s *Shell, sid string) {
	t.Helper()
	f, err := os.Open("../runtime/events/testdata/turn.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		method, params, _ := strings.Cut(sc.Text(), " ")
		params = strings.ReplaceAll(params, `"sessionId":"s1"`, `"sessionId":"`+sid+`"`)
		s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(params)})
	}
}

// A turn that ends puts a line on 新完成, unread while its task is, and
// the line and the task read and unread together, across a restart.
func TestActivityFeedFollowsTheTasksReadState(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt1")
	const sid = "chat-0001"
	replayFeedTurn(t, s, sid)
	tt.Frame()
	s.mu.Lock()
	tk := v.tasks[sid]
	list := append([]activity.Entry(nil), s.doneFeed.list...)
	s.mu.Unlock()
	if tk == nil || len(list) != 1 {
		t.Fatalf("task %v, %d lines", tk != nil, len(list))
	}
	e := list[0]
	if e.Task != sid || e.Workspace != "w1" || e.Title != "do it" || e.Outcome != activity.Done || e.Who == "" || e.At.IsZero() {
		t.Fatalf("%+v", e)
	}
	if !strings.Contains(e.Preview, "done after 2 tool calls") {
		t.Fatalf("preview %q", e.Preview)
	}
	if !tk.meta.Unread {
		t.Fatal("a turn that ended out of sight is not news")
	}
	until(t, tt, s, func() bool {
		got, _ := s.App.Activity().List()
		return len(got) == 1 && got[0].ID == e.ID
	})

	// The tab counts it, the page lists it.
	s.mu.Lock()
	s.page = PageActivity
	s.mu.Unlock()
	tt.Frame()
	for _, want := range []string{"新完成 1", "do it", "已完成", "标为已读", "清除", "全部已读"} {
		if !tt.HasText(want) {
			t.Fatalf("no %q: %v", want, tt.Texts())
		}
	}
	shot(t, tt, "activity-feed")
	click(t, tt, "标为已读")
	s.mu.Lock()
	read := !tk.meta.Unread && s.feedUnread() == 0
	s.mu.Unlock()
	if !read || tt.HasText("新完成 1") || !tt.HasText("清除已读") {
		t.Fatalf("标为已读 did not read the task: %v", tt.Texts())
	}
	until(t, tt, s, func() bool {
		got, _ := s.App.Tasks.Get("w1", sid)
		return !got.Unread
	})

	// 标记为未读 on the task: its line is news again; opening it reads it.
	s.mu.Lock()
	s.setTaskUnread(v, tk, true)
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("新完成 1") {
		t.Fatalf("the task marked unread is not news here: %v", tt.Texts())
	}
	click(t, tt, "打开 do it")
	s.mu.Lock()
	opened := s.page == pageWS+"w1" && v.current == sid && !tk.meta.Unread
	s.mu.Unlock()
	if !opened {
		t.Fatal("the line did not open its task and read it")
	}
	s.mu.Lock()
	s.setTaskUnread(v, tk, true)
	s.mu.Unlock()
	// Unread twice with a read between: only the last save counts.
	s.saves.pending.Wait()
	if got, _ := s.App.Tasks.Get("w1", sid); !got.Unread {
		t.Fatal("the task marked unread was not saved so")
	}

	// After a restart: the line is there, unread as its task is.
	s2 := New(s.App)
	t.Cleanup(s2.saves.pending.Wait)
	s2.Load()
	s2.mu.Lock()
	s2.workspaces = append(s2.workspaces, workspace.Workspace{ID: "w1", Name: "项目 A", Dir: os.TempDir()})
	s2.index["w1"], _ = s.App.Tasks.List("w1")
	s2.mu.Unlock()
	until(t, tt, s2, func() bool { return len(s2.doneFeed.list) == 1 })
	s2.mu.Lock()
	items := s2.feedItems()
	s2.mu.Unlock()
	if len(items) != 1 || items[0].ID != e.ID || !items[0].unread {
		t.Fatalf("after restart: %+v", items)
	}

	// 全部已读, then 清除已读 empties the feed, on disk too.
	s.mu.Lock()
	s.readAllFeed()
	if s.feedUnread() != 0 || tk.meta.Unread {
		t.Fatal("全部已读")
	}
	s.clearReadFeed()
	n := len(s.feedItems())
	s.mu.Unlock()
	if n != 0 {
		t.Fatal("清除已读 kept a read line")
	}
	until(t, tt, s, func() bool {
		got, _ := s.App.Activity().List()
		return len(got) == 0
	})
}

// Clearing a line that is news reads its task, so no older turn of the task
// turns into the news.
func TestActivityClearReadsTheNews(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	const sid = "chat-0001"
	replayFeedTurn(t, s, sid)
	s.mu.Lock()
	defer s.mu.Unlock()
	tk := v.tasks[sid]
	older := s.doneFeed.list[0]
	older.ID = "older"
	s.doneFeed.list = append(s.doneFeed.list, older)
	items := s.feedItems()
	if len(items) != 2 || !items[0].unread || items[1].unread {
		t.Fatalf("%+v", items)
	}
	s.clearFeed(items[0])
	if tk.meta.Unread || len(s.doneFeed.list) != 1 || s.feedUnread() != 0 {
		t.Fatalf("unread %v, %d lines", tk.meta.Unread, len(s.doneFeed.list))
	}
}

// Reading, pinning and renaming a task land after the snapshot saved before
// them, however late that one is written, and before the one saved next.
func TestTaskFieldsSaveInOrder(t *testing.T) {
	s, _ := newShell(t)
	v := openWorkspace(s, "rt1")
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: "chat-order", Title: "old", Runtime: "index"})
	s.mu.Unlock()
	s.saves.pending.Wait()
	for i := range 20 {
		s.saves.mu.Lock() // the snapshot waits here
		s.mu.Lock()
		tk.meta.Unread, tk.meta.Pinned, tk.meta.Title = true, false, "old"
		s.saveTask(v, tk)
		s.setTaskUnread(v, tk, false)
		s.setTaskPinned(v, tk, true)
		s.renameTask(v, tk, "new")
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond) // a write outside the queue gets ahead
		s.saves.mu.Unlock()
		s.saves.pending.Wait()
		if got, _ := s.App.Tasks.Get("w1", tk.meta.ID); got.Unread || !got.Pinned || got.Title != "new" {
			t.Fatalf("round %d: unread=%v pinned=%v title=%q", i, got.Unread, got.Pinned, got.Title)
		}
	}
	s.mu.Lock()
	s.setTaskUnread(v, tk, false)
	tk.meta.Unread = true
	s.saveTask(v, tk)
	s.mu.Unlock()
	s.saves.pending.Wait()
	if got, _ := s.App.Tasks.Get("w1", tk.meta.ID); !got.Unread {
		t.Fatal("an older read mark replaced a newer snapshot")
	}
}

func TestFeedDays(t *testing.T) {
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, time.Local)
	var items []feedItem
	for _, at := range []time.Time{now.Add(-time.Hour), now.Add(-10 * time.Hour), now.AddDate(0, 0, -1).Add(-2 * time.Hour), now.AddDate(0, 0, -3), now.AddDate(0, 0, -9)} {
		items = append(items, feedItem{Entry: activity.Entry{At: at}})
	}
	got := feedDays(items, now)
	if len(got) != 3 || got[0].title != "今天" || len(got[0].items) != 1 || got[1].title != "昨天" || len(got[1].items) != 2 || got[2].title != "更早" || len(got[2].items) != 2 {
		t.Fatalf("%+v", got)
	}
}
