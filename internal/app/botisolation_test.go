package app

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

// A bot's brain is told to keep out of every bot folder (the runtime keeps
// its own open); a runtime anywhere else is told nothing.
func TestBotMemoryBrainPolicy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Alcove")
	a := &App{Layout: paths.Layout{Root: root}}
	want := []string{filepath.Join(root, "bot"), filepath.Join(root, OrgBotDir), filepath.Join(root, OrgBotDir, "bots"), filepath.Join(root, "bots")}
	for _, cwd := range []string{
		filepath.Join(root, "bot"),
		filepath.Join(root, OrgBotDir),
		filepath.Join(root, OrgBotDir, "bots", "code"),
		filepath.Join(root, "bots", "writer"),
		filepath.Join(root, "bots", ".drafts", ".trial-x"),
	} {
		policy := a.botMemoryPolicy(context.Background(), Settings{}, cwd, true)
		if policy.Own != cwd || policy.Shared || !slices.Equal(policy.Roots, want) {
			t.Fatalf("%s: got %+v", cwd, policy)
		}
	}
	for _, cwd := range []string{root, filepath.Join(root, "personal"), filepath.Join(root, "botsy"), filepath.Join(t.TempDir(), "bots", "x")} {
		if policy := a.botMemoryPolicy(context.Background(), Settings{}, cwd, true); policy.Enabled() {
			t.Fatalf("%s is no bot folder but got %+v", cwd, policy)
		}
	}
}

// Sharing retains the protected roots and grants each brain its own folder.
func TestBotMemorySharedPolicy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Alcove")
	a := &App{Layout: paths.Layout{Root: root}}
	cwd := filepath.Join(root, "bots", "writer")
	settings := Settings{Bots: BotsSettings{Memory: BotMemoryShared}}
	policy := a.botMemoryPolicy(context.Background(), settings, cwd, true)
	if !policy.Shared || policy.Own != cwd || !slices.Equal(policy.Roots, a.botBrainRoots()) {
		t.Fatalf("shared brain policy: %+v", policy)
	}
	for _, source := range []string{"bot:writer", "hand:home:code", dailyBrain} {
		ctx := withTask(context.Background(), &tasks.Task{Source: source})
		policy := a.botMemoryPolicy(ctx, settings, t.TempDir(), false)
		if !policy.Shared || policy.Own != "" || !slices.Equal(policy.Roots, a.botBrainRoots()) {
			t.Fatalf("%s: shared executor policy: %+v", source, policy)
		}
		if err := a.checkBotWorkspace(ctx, cwd); err == nil {
			t.Fatalf("%s: allowed task workspace in a bot memory folder", source)
		}
	}
}
