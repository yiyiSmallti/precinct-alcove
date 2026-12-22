package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestSpaceRules(t *testing.T) {
	now := time.Now()
	r := SpaceRow{Active: now.Add(-24 * time.Hour), Git: worktree.Space{Head: "commit", Merged: true}}
	if r.Automatic(SpaceRules{}, now) {
		t.Fatal("enabled by default")
	}
	rules := SpaceRules{Merged: true}
	if !r.Automatic(rules, now) {
		t.Fatal("merged")
	}
	for _, modify := range []func(*SpaceRow){
		func(r *SpaceRow) { r.Active = now.Add(-59 * time.Minute) },
		func(r *SpaceRow) { r.Block = "busy" },
		func(r *SpaceRow) { r.Problem = "git" },
		func(r *SpaceRow) { r.Linked = true },
		func(r *SpaceRow) { r.Git.Head = "" },
		func(r *SpaceRow) { r.Git.Unpushed = 1 },
		func(r *SpaceRow) { r.Git.Dirty = true },
		func(r *SpaceRow) { r.Git.Ignored = true },
		func(r *SpaceRow) { r.Git.Unchanged = true },
	} {
		row := r
		modify(&row)
		if row.Automatic(rules, now) {
			t.Fatalf("unsafe: %+v", row)
		}
	}
	r.Git.Unchanged = true
	if !r.Automatic(SpaceRules{UnchangedDays: 1}, now) || r.Automatic(SpaceRules{InactiveDays: 2}, now) {
		t.Fatal("day boundaries")
	}
}

func TestSpaceSettings(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	path := a.spaceOptionsPath()
	const old = `{"other":42,"columns":[{"id":"in-progress","label":"一","color":2,"icon":"keep"}]}`
	if err = os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := a.SpaceOptions()
	if err != nil || o.Enabled() {
		t.Fatal(err)
	}
	o.Merged = true
	o.Columns[0].Label = "二"
	if err = a.SaveSpaceOptions(o); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path + ".bak"); err != nil || string(b) != old {
		t.Fatal("backup", err)
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "keep") || !strings.Contains(string(b), "other") {
		t.Fatal("unknown settings", err)
	}
	o, err = a.SpaceOptions()
	if err != nil || !o.Merged || o.Columns[0].Label != "二" {
		t.Fatal(o, err)
	}
}

func TestSpaceAttachmentAndCleanup(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	parent, err := a.CreateWorkspace(ctx, "p", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref := tasks.Ref{Workspace: parent.ID, ID: "chat-parent"}
	if err = a.Tasks.Put(parent.ID, tasks.Task{ID: ref.ID, Title: "parent"}); err != nil {
		t.Fatal(err)
	}
	p := t.TempDir()
	for _, name := range []string{"repo", "repo2"} {
		dir, err := worktree.CreateProject(ctx, p, name, "")
		if err != nil {
			t.Fatal(err)
		}
		w, err := a.CreateWorkspace(ctx, name, dir)
		if err != nil {
			t.Fatal(err)
		}
		child, err := a.AttachRepository(ref, w.ID)
		if err != nil || child.Placement.Parent != ref || child.Worktree == nil {
			t.Fatal(child, err)
		}
		if _, err = a.AttachRepository(ref, w.ID); err == nil {
			t.Fatal("duplicate")
		}
	}
	rows, err := a.WorkspaceSpace(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if row.Block != "" || row.Problem != "" || !row.Linked {
		t.Fatalf("%+v", row)
	}
	if _, err = a.CleanSpace(row, true); err == nil {
		t.Fatal("auto bypassed policy")
	}
	if err = a.Tasks.SetPinned(row.Ref.Workspace, row.Ref.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = a.CleanSpace(row, false); err == nil {
		t.Fatal("pin not rechecked")
	}
	if err = os.WriteFile(filepath.Join(rows[1].Info.Path, "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = a.CleanSpace(rows[1], false); err == nil {
		t.Fatal("changed worktree lost")
	}
	if err = a.Tasks.SetPinned(row.Ref.Workspace, row.Ref.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err = a.CleanSpace(row, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Tasks.Get(row.Ref.Workspace, row.Ref.ID); ok {
		t.Fatal("task stayed")
	}
	if _, err = os.Stat(row.Info.Path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(rows[1].Info.Path, "keep.txt")); err != nil {
		t.Fatal(err)
	}
}
