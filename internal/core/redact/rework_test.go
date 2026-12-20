package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStructuralFieldsSurviveSecretReplacement(t *testing.T) {
	src := `{"kind":"user","callId":"user-1","toolName":"user","status":"running","text":"login as user","nested":{"toolName":"user","note":"user said hi"},"list":[{"kind":"user","value":"user"}]}`
	out := Bytes([]byte(src), func(s string) string {
		return strings.ReplaceAll(s, "user", "«secret:DB_USER»")
	})
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("output invalid JSON: %v (%s)", err, out)
	}
	if got["kind"] != "user" || got["callId"] != "user-1" || got["toolName"] != "user" || got["status"] != "running" {
		t.Errorf("structural fields changed: %s", out)
	}
	if got["text"] != "login as «secret:DB_USER»" {
		t.Errorf("text = %v", got["text"])
	}
	nested := got["nested"].(map[string]any)
	if nested["toolName"] != "user" || nested["note"] != "«secret:DB_USER» said hi" {
		t.Errorf("nested = %v", nested)
	}
	item := got["list"].([]any)[0].(map[string]any)
	if item["kind"] != "user" || item["value"] != "«secret:DB_USER»" {
		t.Errorf("list item = %v", item)
	}
}
