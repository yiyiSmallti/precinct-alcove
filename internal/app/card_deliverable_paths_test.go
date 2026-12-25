package app

import (
	"encoding/json"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// TestCardDeliverableKeepsNamedFiles: a bot's delivery that names files keeps
// them on the card, so the card can open them where they are; one that names
// none keeps none, rather than guessing.
func TestCardDeliverableKeepsNamedFiles(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	ctx := t.Context()
	c, err := a.Board.Put(board.Card{ID: "files", Title: "出文件", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true, WorkspaceID: "ws"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c.ID, State: board.Done,
		Deliverable: json.RawMessage(`{"kind":"file","paths":["out/report.pdf","pic.png"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	got := out.(board.Card)
	if got.Deliverable == nil || got.Deliverable.Kind != "files" || len(got.Deliverable.Paths) != 2 ||
		got.Deliverable.Paths[0] != "out/report.pdf" || got.Deliverable.Paths[1] != "pic.png" {
		t.Fatalf("named files lost: %+v", got.Deliverable)
	}
	// The engine's "files" kind carries them the same way.
	c2, err := a.Board.Put(board.Card{ID: "files2", Title: "改了几个文件", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	out2, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c2.ID, State: board.Done,
		Deliverable: json.RawMessage(`{"kind":"files","summary":"改好了","paths":["a.go"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if d := out2.(board.Card).Deliverable; d == nil || len(d.Paths) != 1 || d.Paths[0] != "a.go" {
		t.Fatalf("files kind lost paths: %+v", d)
	}
	// Nothing named: nothing guessed.
	c3, err := a.Board.Put(board.Card{ID: "text", Title: "只回了话", Assignee: "code", Home: a.Identity.ID, Origin: "me", State: board.Running, Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	out3, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: c3.ID, State: board.Done,
		Deliverable: json.RawMessage(`{"kind":"text","text":"好了"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if d := out3.(board.Card).Deliverable; d == nil || len(d.Paths) != 0 {
		t.Fatalf("unnamed delivery guessed paths: %+v", d)
	}
	// The task panel's row for the card carries them too.
	for _, p := range a.boardPanelTasks() {
		if p.ID == c.ID {
			if p.Deliverable == nil || len(p.Deliverable.Paths) != 2 {
				t.Fatalf("panel task lost paths: %+v", p.Deliverable)
			}
			return
		}
	}
	t.Fatal("card not among the panel tasks")
}
