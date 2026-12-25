package shell

// The ways into a task: Index at the head of the sidebar, a project's ＋
// that opens its new-task page, and on that page 交给, the runtime
// that drives the task.
// Failure modes, written before the code:
//   - Index sits among the bots below the projects, so telling her what to
//     do takes scrolling past every task;
//   - a project's ＋ shows on hover alone, so the way to start a task in it
//     is hidden;
//   - 交给 still lists bots among the runtimes;
//   - the words make a card for a bot instead of a task in the project.

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// TestNewTaskPicksARuntime: the sidebar starts with Index; a project's ＋
// opens its new-task page; 交给 there lists the runtimes and no bot, and a
// sentence starts a task in that project, not a card.
func TestNewTaskPicksARuntime(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	withAssistant(s)
	dir := t.TempDir()
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w1", Name: "季度报告", Dir: dir, Profile: "ws-w1", Owner: "personal"})
	s.page = PageTasks
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	tt.Frame()
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 74})
	// ALCOVE_SCREENS keeps what the user sees at each step (entry-*.png).
	shot := func(name string) {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		out := os.Getenv("ALCOVE_SCREENS")
		if out == "" {
			return
		}
		f, err := os.Create(filepath.Join(out, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	shot("entry-sidebar")

	// Index heads the sidebar's bots, above the tasks.
	if idx, list := deskRect(t, tt, s.agentName()), deskRect(t, tt, "任务视图"); idx.Y >= list.Y {
		t.Fatalf("Index is not above 任务 (Index %v, 任务 %v); texts: %v", idx, list, tt.Texts())
	}

	// The project's ＋ is there without hovering, and opens its new-task page.
	if err := tt.Click("在「季度报告」里新建任务"); err != nil {
		t.Fatalf("no ＋ on the project: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == pageWS+"w1" })
	tt.Frame()
	if !tt.HasText("交给") {
		t.Fatalf("the new-task page has no 交给; texts: %v", tt.Texts())
	}
	if err := tt.Click("运行时"); err != nil {
		t.Fatalf("the foot has no 交给 chip: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	shot("entry-new-task-runtimes")
	if tt.HasText("交给「") {
		t.Fatalf("a bot is among the runtimes; texts: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatalf("no composer: %v", err)
	}
	tt.Type("把 data/ 下的报表汇总成季度报告")
	tt.Key(0, ui.KeyEnter)
	until(t, tt, s, func() bool { return len(s.view("w1").tasks) == 1 })
	s.mu.Lock()
	var kind string
	for _, tk := range s.view("w1").tasks {
		kind = tk.meta.RuntimeKind()
	}
	s.mu.Unlock()
	if kind != alrt.KindIndex {
		t.Fatalf("the new task runs on %q, not the default", kind)
	}
	if cards, err := s.App.Board.List(); err != nil || len(cards) != 0 {
		t.Fatalf("a card went out: %+v, %v", cards, err)
	}
}
