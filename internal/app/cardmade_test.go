package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A bot's task for a card starts without asking the owner only in a folder
// Alcove made for that card or its group, never in one of the owner's.
func TestCardTaskAsksOnlyForTheOwnersFolders(t *testing.T) {
	a, list, scratch := t9GroupApp(t, "策划", "美术")
	ctx := context.Background()
	r, err := a.CreateRoom("游戏组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "做出第一关"); err != nil {
		t.Fatal(err)
	}
	newCard := func(in CardInput) board.Card {
		t.Helper()
		c, err := a.CreateCard(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	req := func(c board.Card) sidecar.TaskRequest {
		return sidecar.TaskRequest{ID: "t-" + c.ID, Title: c.Title, Origin: "daily", Bot: c.Assignee, ReviewCard: c.ID}
	}
	where := func(q sidecar.TaskRequest) string { return a.cardMadeProject(ctx, dailyBrain, q, alrt.KindIndex) }

	group := newCard(CardInput{Title: "写开场", Assignee: list[0].ID, Room: r.ID})
	if got := where(req(group)); got == "" || got != group.WorkspaceID {
		t.Fatalf("a card in the group's own project asks: %q, card in %q", got, group.WorkspaceID)
	}
	// A card of no group and no project gets a project of its own.
	alone := newCard(CardInput{Title: "写周报", Assignee: list[0].ID})
	got := where(req(alone))
	w, err := a.Workspaces.Find(got)
	if err != nil || !w.Made || filepath.Dir(w.Dir) != scratch || mustCard(t, a, alone.ID).WorkspaceID != got {
		t.Fatalf("a card without a project: %q %+v %v", got, w, err)
	}
	// The owner's own folder, even beside Alcove's, is theirs to allow.
	mine, err := a.Workspaces.Create("我的网站", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	theirs := newCard(CardInput{Title: "改首页", Assignee: list[0].ID, WorkspaceID: mine.ID})
	if got := where(req(theirs)); got != "" {
		t.Fatalf("started in the owner's folder %q unasked", got)
	}
	for what, change := range map[string]func(*sidecar.TaskRequest){
		"another bot's card": func(q *sidecar.TaskRequest) { q.Bot = list[1].ID },
		"no card":            func(q *sidecar.TaskRequest) { q.ReviewCard = "" },
		"Index":              func(q *sidecar.TaskRequest) { q.Bot = bots.IndexID },
		"a branch":           func(q *sidecar.TaskRequest) { q.Branch = "main" },
		"another device":     func(q *sidecar.TaskRequest) { q.Device = "elsewhere" },
		"a device's request": func(q *sidecar.TaskRequest) { q.ID = "from.x" },
	} {
		q := req(group)
		change(&q)
		if got := where(q); got != "" {
			t.Errorf("%s: started unasked in %q", what, got)
		}
	}
	if got := a.cardMadeProject(ctx, "@else/plugin", req(group), alrt.KindIndex); got != "" {
		t.Errorf("another plugin started unasked in %q", got)
	}
	if got := a.cardMadeProject(ctx, dailyBrain, req(group), "codex"); got != "" {
		t.Errorf("an executor the bot may not use started unasked in %q", got)
	}
	// Moved to a folder of the owner's, it is the owner's.
	if err := a.Workspaces.Move(group.WorkspaceID, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := where(req(group)); got != "" {
		t.Fatalf("started unasked in a project moved elsewhere: %q", got)
	}
}
