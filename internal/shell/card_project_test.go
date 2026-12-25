package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// A card's preview offers 换项目 among personal workspaces and moves the card
// through App.CardAction.
func TestCardPreviewChangeProject(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 800)
	until(t, tt, s, func() bool { return !s.bots.loading })
	one, err := s.App.Workspaces.Create("项目一", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.App.Workspaces.Create("项目二", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	card := board.Card{ID: "card-ws-change", Title: "整理发票", Assignee: "maker", Home: s.App.Identity.ID,
		Origin: "me", Device: "auto", State: board.Queued, WorkspaceID: one.ID}
	if _, err := s.App.Board.Put(card); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{*one, *two}
	s.bots.contacts = []app.Contact{{Home: s.App.Identity.ID, ID: "maker", Name: "小助手"}}
	s.bots.board = []app.BoardItem{{Card: card}}
	s.page, s.taskSel = PageTasks, "b:"+card.ID
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("换项目") {
		t.Fatalf("card preview has no 换项目: %v", tt.Texts())
	}
	if err := tt.Click("换项目"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("项目二")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	until(t, tt, s, func() bool {
		got, err := s.App.Board.Get(card.ID)
		return err == nil && got.WorkspaceID == two.ID
	})
}
