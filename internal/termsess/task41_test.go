package termsess

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestLaunchExtraEnvIsPassedAndNotDropped(t *testing.T) {
	t.Setenv("ALCOVE_TEST_API_KEY", "from-host")
	t.Setenv("ALCOVE_OTHER_SECRET", "drop-me")
	l := Launch{
		ID: "term-1", Socket: "/tmp/sock", Program: Shell,
		ExtraEnv: []string{"ALCOVE_TEST_API_KEY=project-secret-value", "APP_TOKEN=abc"},
	}
	env := l.Env()
	for _, want := range []string{"ALCOVE_TEST_API_KEY=project-secret-value", "APP_TOKEN=abc", EnvSession + "=term-1", EnvSocket + "=/tmp/sock"} {
		found := false
		for _, kv := range env {
			if kv == want {
				found = true
			}
		}
		if !found {
			t.Errorf("Env() missing %q: %v", want, env)
		}
	}
	cmd := strings.Join(l.Command(), " ")
	if runtime.GOOS == "windows" {
		if strings.Contains(cmd, "Remove-Item Env:ALCOVE_TEST_API_KEY") {
			t.Errorf("Windows command drops project secret: %s", cmd)
		}
		if !strings.Contains(cmd, "Remove-Item Env:ALCOVE_OTHER_SECRET") {
			t.Errorf("Windows command should still drop unrelated ALCOVE_* vars: %s", cmd)
		}
	} else {
		if strings.Contains(cmd, "-u ALCOVE_TEST_API_KEY") {
			t.Errorf("shell command drops project secret: %s", cmd)
		}
		if !strings.Contains(cmd, "-u ALCOVE_OTHER_SECRET") {
			t.Errorf("unrelated ALCOVE_* vars should still be dropped: %s", cmd)
		}
	}
}

func TestRecordsRedactProjectSecrets(t *testing.T) {
	dir := t.TempDir()
	rec := &Records{
		Dir:    dir,
		Redact: func(s string) string { return strings.ReplaceAll(s, "rec-secret-1234", "«secret:TOKEN»") },
	}
	if err := rec.SaveManifest(Manifest{ID: "s1", Workspace: "w1", Title: "use rec-secret-1234"}); err != nil {
		t.Fatal(err)
	}
	if err := rec.SaveConversation(events.Snapshot{Entries: []events.Entry{{Kind: events.Assistant, Text: "echo rec-secret-1234"}}}); err != nil {
		t.Fatal(err)
	}
	if err := rec.SaveHistory([]byte("$ env\nTOKEN=rec-secret-1234\n")); err != nil {
		t.Fatal(err)
	}
	if err := rec.Decide(Decision{WorkspaceID: "w1", SessionID: "s1", Tool: "bash", Input: []byte(`{"cmd":"echo rec-secret-1234"}`), Outcome: "allow"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ManifestName, ConversationName, HistoryName, DecisionsName} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "rec-secret-1234") {
			t.Errorf("%s leaked the secret: %s", name, b)
		}
		if !strings.Contains(string(b), "«secret:TOKEN»") {
			t.Errorf("%s was not redacted: %s", name, b)
		}
	}
}
