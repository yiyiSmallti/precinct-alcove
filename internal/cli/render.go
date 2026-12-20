package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

func abs(e *Env, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(e.Cwd, path)
}

// render shows a result to a person: a table, a text, or field by field.
func render(w io.Writer, cmd *Command, raw json.RawMessage) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		fmt.Fprintln(w, string(raw))
		return
	}
	if cmd != nil && cmd.text != "" {
		var s string
		if json.Unmarshal(top[cmd.text], &s) == nil {
			fmt.Fprintln(w, strings.TrimRight(s, "\n"))
			return
		}
	}
	if cmd != nil && cmd.list != "" {
		var rows []map[string]json.RawMessage
		_ = json.Unmarshal(top[cmd.list], &rows)
		table(w, cmd.columns, rows)
		return
	}
	fields(w, raw, "")
}

// fields prints an object's fields in the order it was written in.
func fields(w io.Writer, raw json.RawMessage, indent string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		fmt.Fprintln(w, indent+plain(raw))
		return
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return
		}
		switch {
		case len(v) > 0 && v[0] == '{':
			fmt.Fprintf(w, "%s%v：\n", indent, key)
			fields(w, v, indent+"  ")
		case len(v) > 0 && v[0] == '[':
			var items []json.RawMessage
			_ = json.Unmarshal(v, &items)
			fmt.Fprintf(w, "%s%v：%s\n", indent, key, map[bool]string{true: "（无）"}[len(items) == 0])
			for _, it := range items {
				fmt.Fprintln(w, indent+"  - "+plain(it))
			}
		default:
			fmt.Fprintf(w, "%s%v：%s\n", indent, key, strings.ReplaceAll(plain(v), "\n", "\n"+indent+"  "))
		}
	}
}

func plain(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

func table(w io.Writer, columns []string, rows []map[string]json.RawMessage) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "（没有内容）")
		return
	}
	lines := [][]string{make([]string, len(columns))}
	for i, c := range columns {
		_, lines[0][i], _ = strings.Cut(c, "=")
	}
	for _, r := range rows {
		line := make([]string, len(columns))
		for i, c := range columns {
			key, _, _ := strings.Cut(c, "=")
			line[i] = strings.Join(strings.Fields(plain(r[key])), " ")
		}
		lines = append(lines, line)
	}
	widths := make([]int, len(columns))
	for _, l := range lines {
		for i, cell := range l {
			widths[i] = max(widths[i], width(cell))
		}
	}
	for _, l := range lines {
		var b strings.Builder
		for i, cell := range l {
			b.WriteString(cell)
			if i < len(l)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-width(cell)+2))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// width is how many terminal columns s takes: wide characters take two.
func width(s string) (n int) {
	for _, r := range s {
		n++
		if r >= 0x1100 && r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff || r >= 0xfe30 && r <= 0xfe6f || r >= 0xff00 && r <= 0xff60 || r >= 0x1f300 {
			n++
		}
	}
	return n
}
