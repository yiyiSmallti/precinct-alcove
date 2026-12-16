package app

import (
	"os"
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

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
	for _, id := range []string{"code", "index", "*", OrgCodeID, "missing"} {
		if _, err := a.SetBotAssignee("code", id, true); err == nil {
			t.Fatalf("accepted assignment to %q", id)
		}
	}
	for range 2 {
		b, err := a.SetBotAssignee("code", "maker", true)
		if err != nil || !slices.Equal(b.Permissions.Assign, []string{"maker"}) {
			t.Fatalf("grant: %v, %v", b.Permissions.Assign, err)
		}
	}
	in := CardInput{Assignee: "maker", Title: "准备周报"}
	card, err := a.createCard(ctx, in, "bot:code")
	if err != nil || card.State != board.Proposed {
		t.Fatalf("expected a proposal for the owner, got %v, %v", card.State, err)
	}

	// Index is an explicit local choice. It stays out of peer snapshots,
	// and host checks still apply after the hands are open.
	req := mesh.SandboxOpenRequest{HandRef: mesh.HandRef{CardID: "test", BotID: "code"}, Executors: []string{"index"}}
	if _, err := a.hostOpen(ctx, home, "", req); err == nil {
		t.Fatal("Index usable before grant")
	}
	b, err := a.SetBotExecutors("code", []string{"index", "index"})
	if err != nil || !b.CanAssign("maker") || !slices.Equal(b.Hands.Executors, []string{"index"}) {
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
	if _, err := a.SetBotAssignee("code", "maker", false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.createCard(ctx, in, "bot:code"); err == nil {
		t.Fatal("could still assign after removal")
	}
	if _, err := a.SetBotExecutors("code", nil); err != nil {
		t.Fatal(err)
	}
	if a.executorReady(home, "code", "index") {
		t.Fatal("Index still enabled after removal")
	}
}
