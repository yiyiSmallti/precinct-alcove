package shell

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// onRail reports whether r lies on the rail, whole.
func onRail(r ui.Rect) bool { return r.W > 0 && r.X >= gutter && r.X+r.W <= gutter+railW }

// clickBetween clicks what stands between a and b, beside or under each
// other: for a name the rail shows too, which Click would find first.
func clickBetween(t *testing.T, tt *ui.Tester, a, b string) {
	t.Helper()
	p, q := deskRect(t, tt, a), deskRect(t, tt, b)
	x, y := p.X+p.W/2, (p.Y+p.H+q.Y)/2
	if p.X+p.W <= q.X {
		x, y = (p.X+p.W+q.X)/2, p.Y+p.H/2
	}
	tt.ClickAt(x, y)
	tt.Frame()
}

// TestRailKeepsItsEndsInALowWindow: with many plugins' pages in a window 560
// high, the pages scroll between the rail's two ends, the page in front is
// brought into view, and a long name stays within the rail.
func TestRailKeepsItsEndsInALowWindow(t *testing.T) {
	s, tt := newShell(t)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.SetSize(1280, 560)
	const long = "季度报表与跨部门经营分析看板"
	s.mu.Lock()
	for i := range 8 {
		s.plugins = append(s.plugins, host.Installed{Name: fmt.Sprintf("@precinct/p%d", i), Version: "0.1.0", Capabilities: []string{"sidebar_item"}, Sidecar: "bin/p"})
	}
	s.mu.Unlock()
	for i := range 8 {
		title := fmt.Sprintf("插件页 %d", i)
		if i == 7 {
			title = long
		}
		raw, err := json.Marshal(map[string]string{"id": "nav", "type": "sidebar_item", "title": title})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Register(fmt.Sprintf("@precinct/p%d", i), sidecar.Contribution{ID: "nav", Type: "sidebar_item", Raw: raw}); err != nil {
			t.Fatal(err)
		}
	}
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-1", Title: "检查构建日志", Runtime: "index"})
	v.tasks["chat-1"].err = "构建失败"
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("待处理 1 件"); ok {
		t.Error("the switch repeats the count 看板 shows")
	}
	foot := deskRect(t, tt, "通知记录")
	ends := func() {
		t.Helper()
		for _, name := range []string{"收起侧栏", "通知记录", "反馈"} {
			if r := deskRect(t, tt, name); !onRail(r) || r.Y < 0 || r.Y+r.H > 560 {
				t.Errorf("%s is out of reach at %v", name, r)
			}
		}
	}
	ends()
	// A page in the middle, opened from elsewhere, stands clear of the fade.
	s.mu.Lock()
	s.page = pagePlugin + "@precinct/p3"
	s.mu.Unlock()
	for range 4 {
		tt.Frame()
	}
	if r := deskRect(t, tt, "插件页 3"); !onRail(r) || foot.Y-r.Y-r.H < railFadeH {
		t.Errorf("the page in front at %v is under the fade over the foot at %v", r, foot.Y)
	}
	// The last page opened from elsewhere comes into view between them.
	s.mu.Lock()
	s.page = pagePlugin + "@precinct/p7"
	s.mu.Unlock()
	for range 4 {
		tt.Frame()
	}
	ends()
	r := deskRect(t, tt, long)
	if !onRail(r) || r.Y < deskRect(t, tt, "收起侧栏").Y || r.Y+r.H > foot.Y {
		t.Errorf("the page in front is at %v, the rail's foot starting at %v", r, foot.Y)
	}
	if r := deskRect(t, tt, "待处理 1 件"); !onRail(r) {
		t.Errorf("看板's badge is scrolled off and the switch has no dot: %v", r)
	}
	// Back up by the wheel, the first pages are there to click.
	tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, -2000)
	tt.Frame()
	boardClick(t, tt, "自动化")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != PageAutomations {
		t.Errorf("自动化 opened %s", s.page)
	}
}

// TestRailBadgeSurvivesTheFold: 看板's count stays on the rail with the
// sidebar folded away and opens 待处理; 看板 put away, the switch carries it.
func TestRailBadgeSurvivesTheFold(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	v := taskPage(t, s, t.TempDir())
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "chat-1", Title: "检查构建日志", Runtime: "index"})
	v.tasks["chat-1"].err = "构建失败"
	s.sidebarOff = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	if sidebarDrawn(tt) {
		t.Fatal("the sidebar is not folded")
	}
	if r := deskRect(t, tt, "查看 1 件待处理事项"); !onRail(r) {
		t.Errorf("the count is off the rail at %v", r)
	}
	boardClick(t, tt, "查看 1 件待处理事项")
	s.mu.Lock()
	page := s.page
	s.mu.Unlock()
	if page != PageWaiting {
		t.Errorf("the count opened %s", page)
	}
	// In the window only: saved, the settings load the workspaces again, and
	// the one this test made up is not on disk.
	s.mu.Lock()
	s.settings.Interface.HiddenNav = []string{navBoard}
	s.mu.Unlock()
	tt.Frame()
	if _, ok := tt.Find("查看 1 件待处理事项"); ok {
		t.Error("看板 put away still shows")
	}
	if r := deskRect(t, tt, "待处理 1 件"); !onRail(r) {
		t.Errorf("the switch's dot is at %v", r)
	}
}

// TestBotsFoldAndStayFolded: the heading folds Index and the bots away, and
// Alcove opened again has them folded still.
func TestBotsFoldAndStayFolded(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 860)
	taskPage(t, s, t.TempDir())
	tt.Frame()
	index := s.agentName()
	if _, ok := tt.Find(index); !ok {
		t.Fatalf("no Index in the sidebar: %v", tt.Texts())
	}
	boardClick(t, tt, "收起 Bot 列表")
	if slices.Contains(tt.Texts(), index) {
		t.Fatalf("Index still shows: %v", tt.Texts())
	}
	s.saves.pending.Wait()
	s.mu.Lock()
	s.settings = app.Settings{}
	s.mu.Unlock()
	s.reload()
	until(t, tt, s, func() bool { return s.settings.Interface.BotsFolded })
	tt.Frame()
	boardClick(t, tt, "展开 Bot 列表")
	if _, ok := tt.Find(index); !ok {
		t.Fatalf("Index did not come back: %v", tt.Texts())
	}
}

// TestRailShowsEveryPageInALowWindow: 700 high, the rail draws its buttons
// closer rather than leave its last pages to be scrolled to.
func TestRailShowsEveryPageInALowWindow(t *testing.T) {
	_, tt := newShell(t)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	for _, high := range []int{860, 700} {
		tt.SetSize(1280, high)
		for range 4 {
			tt.Frame()
		}
		foot := deskRect(t, tt, "通知记录")
		for _, name := range []string{"看板", "自动化", "Issue", "成果", "插件", "技能", "MCP"} {
			if r := deskRect(t, tt, name); !onRail(r) || r.Y+r.H > foot.Y {
				t.Errorf("%v high: %s at %v is under the foot at %v", high, name, r, foot.Y)
			}
		}
	}
}
