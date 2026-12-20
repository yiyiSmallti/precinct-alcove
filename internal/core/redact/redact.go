// Package redact masks secret strings inside JSON documents while keeping the
// document valid JSON. Replacing text after marshaling would miss JSON-escaped
// forms of a secret (quotes, backslashes, newlines).
package redact

import (
	"encoding/json"
	"strings"
)

// structuralKeys hold protocol and record fields whose values identify the
// shape of the data, not free text. Masking them (for example a secret value
// "user" turning an entry's kind into «secret:DB_USER») breaks reading the
// record back, so they are left untouched.
var structuralKeys = map[string]bool{
	"kind": true, "callid": true, "toolname": true, "tool": true,
	"agent": true, "agentstatus": true, "agentseq": true, "agenttool": true,
	"workround": true, "workmode": true, "key": true,
	"role": true, "type": true, "status": true, "provider": true,
	"requestid": true, "sessionid": true, "workspaceid": true,
	"outcome": true, "answeredin": true, "device": true,
	"runtime": true, "executor": true, "mode": true,
}

// Bytes parses JSON bytes, replaces every free-text string value through fn
// and re-marshals the document. Invalid JSON or a failing replacement leaves
// the input unchanged.
func Bytes(b []byte, fn func(string) string) []byte {
	return bytesWith(b, fn, true)
}

// BytesAll is Bytes for free-form JSON payloads such as tool arguments:
// every string value is passed through fn, regardless of its field name.
// Only a record's own schema fields are structural; a tool call may use
// any name (key, type, mode, tool, ...) for user data.
func BytesAll(b []byte, fn func(string) string) []byte {
	return bytesWith(b, fn, false)
}

func bytesWith(b []byte, fn func(string) string, skipStructural bool) []byte {
	if fn == nil || len(b) == 0 {
		return b
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return b
	}
	out, err := json.Marshal(redactValue(v, fn, skipStructural))
	if err != nil {
		return b
	}
	return out
}

// Value walks a decoded JSON value and replaces every free-text string with
// fn(s). Structural fields (kind, callId, ...) are preserved verbatim.
func Value(v any, fn func(string) string) any {
	if fn == nil {
		return v
	}
	return redactValue(v, fn, true)
}

func redactValue(v any, fn func(string) string, skipStructural bool) any {
	switch x := v.(type) {
	case string:
		return fn(x)
	case []any:
		for i := range x {
			x[i] = redactValue(x[i], fn, skipStructural)
		}
		return x
	case map[string]any:
		for k := range x {
			if skipStructural && structuralKeys[strings.ToLower(k)] {
				continue
			}
			x[k] = redactValue(x[k], fn, skipStructural)
		}
		return x
	case json.RawMessage:
		if len(x) == 0 {
			return x
		}
		var inner any
		if json.Unmarshal(x, &inner) != nil {
			return x
		}
		b, err := json.Marshal(redactValue(inner, fn, skipStructural))
		if err != nil {
			return x
		}
		return json.RawMessage(b)
	default:
		return v
	}
}
