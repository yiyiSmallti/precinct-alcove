package app

import (
	"os"
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// grantAssign writes permissions.assign into a bot's own file.
func grantAssign(t *testing.T, a *App, id string, to ...string) {
	t.Helper()
	b, err := a.Bots.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	b.Permissions.Assign = to
	if _, err := a.PutBot(b.Def, ""); err != nil {
		t.Fatal(err)
	}
}

func TestBotAccessGrants(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{DataDir: t.TempDir(), IndexBin: exe, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, home := t.Context(), a.Identity.ID
	// Bots do not hand work to each other, whatever an older bot.json grants.
	grantAssign(t, a, "code", "maker", "*")
	if _, err := a.createCard(ctx, CardInput{Assignee: "maker", Title: "准备周报"}, "bot:code"); err == nil {
		t.Fatal("a bot gave another a card")
	}
	if list, _ := a.Board.List(); len(list) != 0 {
		t.Fatalf("a refused card is on the board: %+v", list)
	}
	infos, err := a.BotInfos()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range infos {
		if b.ID == "code" && len(b.Permissions.Assign) != 0 {
			t.Fatalf("the brain is told of the grant: %v", b.Permissions.Assign)
		}
	}
	// Loom's scripts for Mason are the exception, and wait for the owner.
	in := CardInput{Assignee: "code", Title: "写脚本"}
	card, err := a.createCard(ctx, in, "bot:maker")
	if err != nil || card.State != board.Proposed {
		t.Fatalf("expected a proposal for the owner, got %v, %v", card.State, err)
	}
	grantAssign(t, a, "maker")
	if _, err := a.createCard(ctx, in, "bot:maker"); err == nil {
		t.Fatal("could still assign after removal")
	}

	// Index is an explicit local choice. It stays out of peer snapshots,
	// and host checks still apply after the hands are open.
	req := mesh.SandboxOpenRequest{HandRef: mesh.HandRef{CardID: "test", BotID: "code"}, Executors: []string{"index"}}
	if _, err := a.hostOpen(ctx, home, "", req); err == nil {
		t.Fatal("Index usable before grant")
	}
	b, err := a.SetBotExecutors("code", []string{"index", "index"})
	if err != nil || !slices.Equal(b.Hands.Executors, []string{"index"}) {
		t.Fatalf("executor grant: %v, %v", b.Def, err)
	}
	if _, err := a.hostOpen(ctx, "peer", "", req); err == nil {
		t.Fatal("peer can run the local Index")
	}
	if a.executorReady(home, "code", "") {
		t.Fatal("empty executor became Index")
	}
	p := a.placements(ctx, b, board.Card{}, HandNeeds{Executors: req.Executors}, "")
	if len(p.Candidates) != 1 || p.Candidates[0].Device != home {
		t.Fatalf("Index placement: %+v", p)
	}
	for _, ex := range a.placementFacts().Executors {
		if ex.Kind == "index" {
			t.Fatal("Index advertised to peers")
		}
	}
	if _, err := a.hostOpen(ctx, home, "", req); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBotExecutors("code", nil); err != nil {
		t.Fatal(err)
	}
	if a.executorReady(home, "code", "index") {
		t.Fatal("Index still enabled after removal")
	}
}
