package shell

// The ways into a task: Index at the head of the sidebar, a project's ＋
// that opens its new-task page, and on that page 交给 — Index, or a bot
// whose card is bound to the project.
// Failure modes, written before the code:
//   - Index sits among the bots below the projects, so telling her what to
//     do takes scrolling past every task;
//   - a project's ＋ shows on hover alone, so the way to start a task in it
//     is hidden;
//   - picking a bot on the new-task page still sends the words to Index's
//     runtime, or makes a card bound to no project (Mason refuses those);
//   - the card is made but the window stays on an empty new-task page.

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// TestNewTaskHandedToABot: the sidebar starts with Index; a project's ＋
// opens its new-task page; 交给「Mason」 and a sentence make Mason's card in
// that project and open Mason's page, which lists it in hand.
func TestNewTaskHandedToABot(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	dir := t.TempDir()
	s.mu.Lock()
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w1", Name: "季度报告", Dir: dir, Profile: "ws-w1", Owner: "personal"})
	s.page = PageTasks
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	tt.Frame()
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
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

	// Index heads the sidebar, above 看板.
	idx, nt := -1, -1
	for i, x := range tt.Texts() {
		if x == s.agentName() && idx < 0 {
			idx = i
		}
		if x == "看板" && nt < 0 {
			nt = i
		}
	}
	if idx < 0 || nt < 0 || idx > nt {
		t.Fatalf("Index is not above 看板 (index %d, 看板 %d); texts: %v", idx, nt, tt.Texts())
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
	// 交给 holds every way the task goes: a bot among them, in the one
	// menu the foot has, not a second row of chips under the box.
	if err := tt.Click("运行时"); err != nil {
		t.Fatalf("the foot has no 交给 chip: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("交给「Mason」"); err != nil {
		t.Fatalf("no Mason to hand to: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("描述一个任务，「Mason」会在「季度报告」里完成；要动文件夹外的东西会先问你。") {
		t.Fatalf("the page does not say Mason takes it; texts: %v", tt.Texts())
	}
	// The runtime and permission chips are Index's; a bot's task runs as
	// the bot sets it.
	if tt.HasText("工作区内直接做") || tt.HasText("独立副本") {
		t.Fatalf("the runtime chips still show for Mason's task; texts: %v", tt.Texts())
	}
	shot("entry-new-task-mason")

	if err := tt.Click("消息"); err != nil {
		t.Fatalf("no composer: %v", err)
	}
	tt.Type("把 data/ 下的报表汇总成季度报告")
	tt.Key(0, ui.KeyEnter)
	until(t, tt, s, func() bool {
		ct, ok := s.contact(s.page)
		return ok && ct.ID == "code"
	})

	// The card is Mason's, bound to the project, from the owner.
	var found bool
	cards, err := s.App.Board.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		if c.Title == "把 data/ 下的报表汇总成季度报告" {
			found = true
			if c.Assignee != "code" || c.WorkspaceID != "w1" || c.Origin != "me" {
				t.Fatalf("card %+v: want Mason's, in w1, from me", c)
			}
		}
	}
	if !found {
		t.Fatalf("no card was made; board: %+v", cards)
	}
	s.mu.Lock()
	v := s.view("w1")
	n := len(v.tasks)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("the words went to a runtime task too (%d tasks in w1)", n)
	}
	until(t, tt, s, func() bool { return len(s.bots.board) >= 1 && !s.bots.loading })
	tt.Frame()
	if !tt.HasText("把 data/ 下的报表汇总成季度报告") {
		t.Fatalf("Mason's page does not list the card; texts: %v", tt.Texts())
	}
	shot("entry-mason-page")
}
