// Package redact masks secret strings inside JSON documents while keeping the
// document valid JSON. Replacing text after marshaling would miss JSON-escaped
// forms of a secret (quotes, backslashes, newlines).
package redact

import "encoding/json"

// Bytes parses JSON bytes, replaces every string value through fn and
// re-marshals the document. Invalid JSON or a failing replacement leaves the
// input unchanged.
func Bytes(b []byte, fn func(string) string) []byte {
	if fn == nil || len(b) == 0 {
		return b
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return b
	}
	out, err := json.Marshal(Value(v, fn))
	if err != nil {
		return b
	}
	return out
}

// Value walks a decoded JSON value and replaces every string with fn(s).
func Value(v any, fn func(string) string) any {
	if fn == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return fn(x)
	case []any:
		for i := range x {
			x[i] = Value(x[i], fn)
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = Value(x[k], fn)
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
		b, err := json.Marshal(Value(inner, fn))
		if err != nil {
			return x
		}
		return json.RawMessage(b)
	default:
		return v
	}
}
