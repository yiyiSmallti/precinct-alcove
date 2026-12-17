package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBytesMasksStringValuesAndKeepsJSONValid(t *testing.T) {
	src := `{"token":"sk-secret-1234","nested":{"note":"uses sk-secret-1234 and sk-secret-1234"},"list":["ok","sk-secret-1234",3],"key-name":"untouched"}`
	out := Bytes([]byte(src), func(s string) string {
		return strings.ReplaceAll(s, "sk-secret-1234", "«secret:TOKEN»")
	})
	if strings.Contains(string(out), "sk-secret-1234") {
		t.Fatalf("secret still present: %s", out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("output is not valid JSON: %v (%s)", err, out)
	}
	if got["token"] != "«secret:TOKEN»" {
		t.Errorf("token = %v", got["token"])
	}
	if got["key-name"] != "untouched" {
		t.Errorf("unrelated value changed: %s", out)
	}
	nested := got["nested"].(map[string]any)
	if nested["note"] != "uses «secret:TOKEN» and «secret:TOKEN»" {
		t.Errorf("nested note = %v", nested["note"])
	}
}

func TestBytesMasksJSONEscapedForms(t *testing.T) {
	secret := "line1\n\"quoted\"\\end"
	v := map[string]string{"text": "before " + secret + " after"}
	b, _ := json.Marshal(v)
	out := Bytes(b, func(s string) string { return strings.ReplaceAll(s, secret, "[REDACTED]") })
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["text"] != "before [REDACTED] after" {
		t.Errorf("text = %q", got["text"])
	}
}

func TestBytesLeavesInvalidJSONAndNilCallbackAlone(t *testing.T) {
	bad := []byte(`{"token":`)
	if got := Bytes(bad, func(string) string { return "x" }); string(got) != string(bad) {
		t.Errorf("invalid JSON changed: %s", got)
	}
	src := []byte(`{"a":"b"}`)
	if got := Bytes(src, nil); string(got) != string(src) {
		t.Errorf("nil callback changed input: %s", got)
	}
}

func TestValueHandlesRawMessage(t *testing.T) {
	in := map[string]any{"raw": json.RawMessage(`{"k":"s3cr3t"}`), "plain": "s3cr3t"}
	out := Value(in, func(s string) string { return strings.ReplaceAll(s, "s3cr3t", "x") }).(map[string]any)
	if out["plain"] != "x" {
		t.Errorf("plain = %v", out["plain"])
	}
	raw, ok := out["raw"].(json.RawMessage)
	if !ok {
		t.Fatalf("raw type = %T", out["raw"])
	}
	if strings.Contains(string(raw), "s3cr3t") || !strings.Contains(string(raw), `"x"`) {
		t.Errorf("raw = %s", raw)
	}
}
