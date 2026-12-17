package termsess

import (
	"encoding/json"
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

func TestDecideRedactsSecretToolInputUnderStructuralFieldNames(t *testing.T) {
	dir := t.TempDir()
	const secret = "gkfjsl-woeurn-9931"
	rec := &Records{
		Dir:    dir,
		Redact: func(s string) string { return strings.ReplaceAll(s, secret, "«secret:PROJECT_KEY»") },
	}
	input := []byte(`{"key":"` + secret + `","type":"` + secret + `","args":{"key":"` + secret + `"}}`)
	if err := rec.Decide(Decision{
		WorkspaceID: "w1", SessionID: "s1", RequestID: "req-1", Tool: "mcp",
		Input: input, Outcome: "allow",
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, DecisionsName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatalf("decisions.jsonl leaked secret in tool args: %s", b)
	}
	if strings.Count(string(b), "«secret:PROJECT_KEY»") != 3 {
		t.Fatalf("tool argument secret values were not all redacted: %s", b)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &row); err != nil {
		t.Fatalf("decisions.jsonl invalid: %v (%s)", err, b)
	}
	if row["workspaceId"] != "w1" || row["sessionId"] != "s1" || row["tool"] != "mcp" {
		t.Errorf("record schema fields changed: %v", row)
	}
}
