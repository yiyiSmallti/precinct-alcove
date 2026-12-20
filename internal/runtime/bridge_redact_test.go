package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBridgeAuditRedactsSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decisions.jsonl")
	b := newTestBridge(nil, path)
	b.Redact = func(s string) string { return strings.ReplaceAll(s, "audit-secret-1234", "«secret:TOKEN»") }
	if err := b.audit(map[string]any{"kind": "approval", "reason": "needs audit-secret-1234", "nested": map[string]any{"value": "audit-secret-1234"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "audit-secret-1234") {
		t.Fatalf("audit log leaked the secret: %s", raw)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &rec); err != nil {
		t.Fatalf("audit line is not valid JSON: %v (%s)", err, raw)
	}
	if rec["reason"] != "needs «secret:TOKEN»" {
		t.Errorf("reason = %v", rec["reason"])
	}
}
