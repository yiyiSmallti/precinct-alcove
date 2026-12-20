package app

import (
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCLIAccountIsolation(t *testing.T) {
	s := &cliusage.Store{Path: filepath.Join(t.TempDir(), "test.json"), Secrets: &credentials.MemorySecrets{}}
	a := &App{CLI: s}
	if err := s.Add(cliusage.Claude, "home", "", "fake"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Read()
	acct := c.Accounts[0]
	if err := s.Switch(cliusage.Claude, "", acct.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ kind, owner string }{{"claude-code-native", "owner"}, {"claude-code", ""}, {"codex-native", ""}, {"index", ""}} {
		env, generation, err := a.cliLaunch(test.kind, test.owner, nil)
		if err != nil || len(env) != 0 || generation != "" {
			t.Fatal("unexpected account injection", test)
		}
	}
	env, gen, err := cliEnvironment(acct, "fake", nil)
	if err != nil || !strings.HasPrefix(gen, "cli/"+acct.ID+"/") || !slices.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN=fake") {
		t.Fatal("claude launch")
	}
	_, nextGen, _ := cliEnvironment(acct, "refreshed-token", nil)
	if nextGen == gen {
		t.Fatal("token change did not change launch generation")
	}
	bin, _ := os.Executable()
	env, gen, err = cliEnvironment(cliusage.Account{Provider: cliusage.Codex, ID: "id", AccountID: "org"}, "fake", []string{"PRECINCT_RUNTIME_BIN=" + bin})
	if err != nil || !strings.HasPrefix(gen, "cli/id/") || !slices.Contains(env, "ALCOVE_CODEX_TOKEN=fake") || !slices.Contains(env, "ALCOVE_CODEX_ACCOUNT=org") {
		t.Fatal("codex launch")
	}
	b, _ := os.ReadFile(s.Path)
	if strings.Contains(string(b), "fake") {
		t.Fatal("token in metadata")
	}
}
func TestCLIProcessTree(t *testing.T) {
	samples := map[int]Sample{1: {CPU: 5, RSS: 10}, 2: {Parent: 1, CPU: 12, RSS: 20}, 3: {Parent: 2, CPU: 18, RSS: 40}, 4: {Parent: 8, CPU: 50, RSS: 80}}
	if sum := samples[1].tree(1, samples); sum.CPU != 35 || sum.RSS != 70 {
		t.Fatal(sum)
	}
}

func TestCLIKeepAwakePreservesSettings(t *testing.T) {
	a := invApp(t)
	path := a.Layout.Settings()
	original := `{"other":{"number":9007199254740993},"keepAwake":false}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveKeepAwake(true); err != nil {
		t.Fatal(err)
	}
	backup, _ := os.ReadFile(path + ".bak")
	current, _ := os.ReadFile(path)
	st, err := a.Settings()
	if err != nil || !st.KeepAwake || string(backup) != original || !strings.Contains(string(current), "9007199254740993") {
		t.Fatal(err, string(current), string(backup))
	}
}
