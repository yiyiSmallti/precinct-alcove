package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// A bot's brain is told to keep out of every bot folder (the runtime keeps
// its own open); a runtime anywhere else is told nothing.
func TestBotDenyEnv(t *testing.T) {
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
		env := a.botDenyEnv(cwd)
		if len(env) != 1 || !strings.HasPrefix(env[0], DenyDirsEnv+"=") {
			t.Fatalf("%s: got %v", cwd, env)
		}
		got := strings.Split(strings.TrimPrefix(env[0], DenyDirsEnv+"="), string(os.PathListSeparator))
		if !slices.Equal(got, want) {
			t.Fatalf("%s: denied %v, want %v", cwd, got, want)
		}
	}
	for _, cwd := range []string{root, filepath.Join(root, "personal"), filepath.Join(root, "botsy"), filepath.Join(t.TempDir(), "bots", "x")} {
		if env := a.botDenyEnv(cwd); env != nil {
			t.Fatalf("%s is no bot folder but got %v", cwd, env)
		}
	}
}

// With the bots' memory made shared, no bot's brain is kept out of any
// folder; back to isolated, it is again.
func TestBotDenyEnvShared(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Alcove")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	a := &App{Layout: paths.Layout{Root: root}}
	cwd := filepath.Join(root, "bots", "writer")
	s, _ := a.Settings()
	s.Bots.Memory = BotMemoryShared
	if err := a.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if env := a.botDenyEnv(cwd); env != nil {
		t.Fatalf("shared memory but got %v", env)
	}
	s.Bots.Memory = ""
	if err := a.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if env := a.botDenyEnv(cwd); len(env) != 1 {
		t.Fatalf("isolated memory but got %v", env)
	}
}
