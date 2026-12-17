package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentStatusHooks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := StatusPath("gemini")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	old := `{"other":9007199254740993,"hooks":{"BeforeTool":[{"hooks":[{"command":"keep"}]}]}}`
	if err := os.WriteFile(p, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, true, false} {
		if err := ChangeStatusHooks("gemini", "node", "script", on); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil || !json.Valid(b) || !strings.Contains(string(b), "9007199254740993") || !strings.Contains(string(b), "keep") || strings.Count(string(b), "status-BeforeTool") != map[bool]int{true: 1}[on] {
			t.Fatal(err, string(b))
		}
	}
	backups, _ := filepath.Glob(p + ".alcove-*.bak")
	b, _ := os.ReadFile(backups[0])
	if string(b) != old {
		t.Fatal("missing backup")
	}
	if r, ok := StatusReport("qwen", "status-PermissionRequest"); !ok || r.State != "blocked" || r.Kind != "permission" {
		t.Fatal(r)
	}
	if _, ok := StatusReport("claude", "status-Stop"); ok {
		t.Fatal("interferes with existing hooks")
	}
}
