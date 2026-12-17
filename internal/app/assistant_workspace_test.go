package app

// workspace.create, Index making a project folder.
// Failure modes, written before the code:
//   - a path through a link in home (~/link → elsewhere) makes and registers
//     a folder outside home;
//   - "~", "~/..", a relative path or one outside home is taken;
//   - a second call for the same folder fails instead of giving it back;
//   - a folder that is an organisation's or a plugin's workspace comes back
//     as a project of hers, and her cards there are placed on no device;
//   - a card of hers names a project that does not exist.

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func TestAssistantWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	w, err := a.assistantWorkspace(ctx, "", "季度报告", "~/Projects/report")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(home, "Projects", "report")); err != nil || !st.IsDir() {
		t.Fatalf("the folder was not made: %v", err)
	}
	if w.Name != "季度报告" {
		t.Fatalf("name %q", w.Name)
	}
	again, err := a.assistantWorkspace(ctx, "", "", filepath.Join(home, "Projects", "report"))
	if err != nil || again.ID != w.ID {
		t.Fatalf("the same folder again: %+v, %v; want %s", again, err, w.ID)
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"~", "~/..", "Projects/x", outside + "/x", "~/link/x", "~/link"} {
		if got, err := a.assistantWorkspace(ctx, "", "", dir); err == nil {
			t.Fatalf("%q was taken: %+v", dir, got)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
		t.Fatal("a folder was made through the link, outside home")
	}

	// An organisation's workspace is not hers to hand out.
	org := filepath.Join(home, "org-repo")
	if err := os.MkdirAll(org, 0o755); err != nil {
		t.Fatal(err)
	}
	ow, err := a.CreateWorkspace(ctx, "组织仓库", org)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Workspaces.SetOwner(ow.ID, "@precinct/cloister"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.assistantWorkspace(ctx, "", "", org); err == nil {
		t.Fatalf("an organisation's workspace came back: %+v", got)
	}

	// Her cards: a project of hers goes, one that does not exist or is the
	// organisation's does not.
	if _, err := a.cardsCreate(ctx, "index", sidecar.CardInput{Title: "写报告", Assignee: "code", WorkspaceID: w.ID}); err != nil {
		t.Fatalf("a card in her project: %v", err)
	}
	for _, id := range []string{"nope", ow.ID} {
		if _, err := a.cardsCreate(ctx, "index", sidecar.CardInput{Title: "写报告", Assignee: "code", WorkspaceID: id}); err == nil {
			t.Fatalf("a card in %q was made", id)
		}
	}
}
