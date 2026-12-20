package app

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Taking hooks out of another program's settings file. The file is the
// user's: members keep their order, and what is not removed keeps its bytes
// (a number too large for a float, a "&&" in a command), so that a look at
// the difference shows the removed hooks and nothing else.

type jsonMember struct {
	key   string
	value json.RawMessage
}

// members reads an object in order.
func members(raw []byte) ([]jsonMember, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil {
		return nil, err
	} else if t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var out []jsonMember
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, jsonMember{k.(string), v})
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("text after the JSON object")
	}
	return out, nil
}

func writeMembers(ms []jsonMember) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		_ = e.Encode(m.key) // a string always encodes
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func writeList(list []json.RawMessage) []byte {
	return append(append([]byte{'['}, bytes.Join(rawBytes(list), []byte{','})...), ']')
}

func rawBytes(list []json.RawMessage) [][]byte {
	out := make([][]byte, len(list))
	for i, r := range list {
		out[i] = r
	}
	return out
}

// stripHooks takes the hooks whose command is own out of the "hooks" of a
// settings file, with the groups and events they leave empty, and returns
// the file and how many hooks went.
func stripHooks(src []byte, own func(command string) bool) ([]byte, int, error) {
	top, err := members(src)
	if err != nil {
		return nil, 0, err
	}
	removed := 0
	var keptTop []jsonMember
	for _, m := range top {
		events, err := members(m.value)
		if m.key != "hooks" || err != nil {
			keptTop = append(keptTop, m)
			continue
		}
		var kept []jsonMember
		before := removed
		for _, ev := range events {
			list, n := stripHookList(ev.value, own)
			removed += n
			if n > 0 && list == nil {
				continue
			}
			kept = append(kept, jsonMember{ev.key, list})
		}
		switch {
		case removed == before:
			keptTop = append(keptTop, m)
		case len(kept) > 0:
			keptTop = append(keptTop, jsonMember{m.key, writeMembers(kept)})
		}
	}
	if removed == 0 {
		return src, 0, nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, writeMembers(keptTop), "", "  "); err != nil {
		return nil, 0, err
	}
	out.WriteByte('\n')
	return out.Bytes(), removed, nil
}

// stripHookList filters a list of hooks, or of groups with "hooks" lists of
// their own; nil when nothing is left.
func stripHookList(raw json.RawMessage, own func(string) bool) (json.RawMessage, int) {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return raw, 0
	}
	removed := 0
	var kept []json.RawMessage
	for _, item := range list {
		ms, err := members(item)
		if err != nil {
			kept = append(kept, item)
			continue
		}
		gone, changed := false, 0
		for i, m := range ms {
			var cmd string
			switch m.key {
			case "command":
				if json.Unmarshal(m.value, &cmd) == nil && own(cmd) {
					gone = true
					changed = 1
				}
			case "hooks":
				inner, n := stripHookList(m.value, own)
				changed += n
				if n > 0 && inner == nil {
					gone = true
				}
				ms[i].value = inner
			}
		}
		removed += changed
		switch {
		case gone:
		case changed > 0:
			kept = append(kept, writeMembers(ms))
		default:
			kept = append(kept, item)
		}
	}
	if removed == 0 {
		return raw, 0
	}
	if len(kept) == 0 {
		return nil, removed
	}
	return writeList(kept), removed
}
