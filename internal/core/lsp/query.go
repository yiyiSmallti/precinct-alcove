package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

const (
	maxLocations  = 500
	maxSymbols    = 5000
	maxTargetSize = 8 << 20 // of a file a location is in
	maxHover      = 32 << 10
)

// Query is what is asked: about the byte Offset of File, one of Docs.
type Query struct {
	Target Target
	Docs   []Doc
	File   string
	Offset int
}

// Location is a place in the code, as editorx tells one.
type Location = editorx.Reference

// Hover is what a server says of the text from Start to End.
type Hover struct {
	Markdown   string
	Start, End int
}

type textDocument struct {
	URI string `json:"uri"`
}

type positionParams struct {
	TextDocument textDocument   `json:"textDocument"`
	Position     *Position      `json:"position,omitempty"`
	Context      map[string]any `json:"context,omitempty"`
}

// ask sends the question once the server has the texts, and returns them.
func (m *Manager) ask(ctx context.Context, q Query, capability, method string, p positionParams, at bool, out any) (map[string]string, error) {
	s, err := m.acquire(ctx, q.Target)
	if err != nil {
		return nil, err
	}
	defer m.release(s)
	if !s.provides(capability) {
		return nil, ErrUnsupported
	}
	texts, err := s.sync(ctx, q.Docs)
	if err != nil {
		return nil, err
	}
	file := filepath.Clean(q.File)
	text, ok := texts[file]
	if !ok {
		return nil, ErrUnsupported
	}
	p.TextDocument.URI = pathURI(file)
	if at {
		pos := positionAt(text, q.Offset)
		p.Position = &pos
	}
	return texts, s.conn.Call(ctx, method, p, out)
}

// Definition is where the name at the query's offset is defined.
func (m *Manager) Definition(ctx context.Context, q Query) ([]Location, error) {
	var raw json.RawMessage
	texts, err := m.ask(ctx, q, "definitionProvider", "textDocument/definition", positionParams{}, true, &raw)
	if err != nil {
		return nil, err
	}
	return locations(raw, texts, q.Target.Root), nil
}

// References is where that name is used, and defined.
func (m *Manager) References(ctx context.Context, q Query) (out []Location, partial bool, err error) {
	var raw json.RawMessage
	p := positionParams{Context: map[string]any{"includeDeclaration": true}}
	texts, err := m.ask(ctx, q, "referencesProvider", "textDocument/references", p, true, &raw)
	if err != nil {
		return nil, false, err
	}
	out = locations(raw, texts, q.Target.Root)
	return out, len(out) >= maxLocations, nil
}

type location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
	// Of a LocationLink.
	TargetURI            string `json:"targetUri"`
	TargetSelectionRange Range  `json:"targetSelectionRange"`
}

// list reads a value that is null, one T or several.
func list[T any](raw json.RawMessage) []T {
	raw = bytes.TrimSpace(raw)
	var out []T
	if bytes.HasPrefix(raw, []byte("[")) {
		_ = json.Unmarshal(raw, &out)
	} else if bytes.HasPrefix(raw, []byte("{")) {
		var one T
		if json.Unmarshal(raw, &one) == nil {
			out = append(out, one)
		}
	}
	return out
}

// locations turns the server's places into ours. A file open in an editor is
// read there, others on the disk; a place in no file, as in a .jar, is left
// out.
func locations(raw json.RawMessage, texts map[string]string, root string) []Location {
	real, _ := filepath.EvalSymlinks(root)
	read := map[string]string{}
	seen := map[Location]bool{}
	var out []Location
	for _, l := range list[location](raw) {
		uri, r := l.URI, l.Range
		if l.TargetURI != "" {
			uri, r = l.TargetURI, l.TargetSelectionRange
		}
		path := uriPath(uri)
		if path == "" {
			continue
		}
		// A server that resolves links names the project's files elsewhere
		// than the workspace does.
		if real != "" && real != root && !editorx.Within(root, path) && editorx.Within(real, path) {
			if rel, err := filepath.Rel(real, path); err == nil {
				path = filepath.Join(root, rel)
			}
		}
		text, ok := texts[path]
		if !ok {
			if text, ok = read[path]; !ok {
				text = readText(path)
				read[path] = text
			}
		}
		at := offsetOf(text, r.Start)
		start := strings.LastIndexByte(text[:at], '\n') + 1
		to := len(text)
		if nl := strings.IndexByte(text[at:], '\n'); nl >= 0 {
			to = at + nl
		}
		loc := Location{File: path, Line: r.Start.Line + 1, Col: at - start + 1, Preview: preview(text[start:to], at-start)}
		if seen[loc] {
			continue
		}
		seen[loc] = true
		if out = append(out, loc); len(out) >= maxLocations {
			break
		}
	}
	return out
}

// preview is the part of line around at that fits a row.
func preview(line string, at int) string {
	from := 0
	if at > 80 {
		from = at - 60
		for from < at && !utf8.RuneStart(line[from]) {
			from++
		}
	}
	return editorx.Clip(strings.TrimSpace(line[from:]), 160)
}

func readText(path string) string {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTargetSize))
	if err != nil {
		return ""
	}
	return string(b)
}

// Hover is what the name at the query's offset is; its Markdown is "" when
// the server has nothing to say.
func (m *Manager) Hover(ctx context.Context, q Query) (Hover, error) {
	var r struct {
		Contents json.RawMessage `json:"contents"`
		Range    *Range          `json:"range"`
	}
	texts, err := m.ask(ctx, q, "hoverProvider", "textDocument/hover", positionParams{}, true, &r)
	if err != nil {
		return Hover{}, err
	}
	h := Hover{Markdown: editorx.Clip(hoverText(r.Contents), maxHover)}
	text := texts[filepath.Clean(q.File)]
	if r.Range != nil {
		h.Start, h.End = offsetOf(text, r.Range.Start), offsetOf(text, r.Range.End)
	} else {
		_, h.Start, h.End = editorx.WordAt(text, q.Offset)
	}
	return h, nil
}

// hoverText is the Markdown of the forms a hover's contents take.
func hoverText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if bytes.HasPrefix(raw, []byte("[")) {
		var parts []string
		for _, one := range list[json.RawMessage](raw) {
			if t := hoverText(one); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var c struct{ Kind, Language, Value string }
	if json.Unmarshal(raw, &c) != nil || strings.TrimSpace(c.Value) == "" {
		return ""
	}
	switch {
	case c.Language != "":
		return fence(c.Language, c.Value)
	case c.Kind == "plaintext":
		return fence("", c.Value)
	}
	return strings.TrimSpace(c.Value)
}

func fence(lang, text string) string {
	marks := "```"
	for strings.Contains(text, marks) {
		marks += "`"
	}
	return marks + lang + "\n" + strings.Trim(text, "\n") + "\n" + marks
}

type documentSymbol struct {
	Name           string           `json:"name"`
	Kind           int              `json:"kind"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []documentSymbol `json:"children"`
	// Of a SymbolInformation.
	Location *struct {
		Range Range `json:"range"`
	} `json:"location"`
	ContainerName string `json:"containerName"`
}

// Symbols is what the query's file declares, each after what it is in.
func (m *Manager) Symbols(ctx context.Context, q Query) ([]editorx.Symbol, error) {
	var raw json.RawMessage
	texts, err := m.ask(ctx, q, "documentSymbolProvider", "textDocument/documentSymbol", positionParams{}, false, &raw)
	if err != nil {
		return nil, err
	}
	file := filepath.Clean(q.File)
	lines := strings.Split(texts[file], "\n")
	var out []editorx.Symbol
	var add func(syms []documentSymbol, level int, local bool)
	add = func(syms []documentSymbol, level int, local bool) {
		for _, s := range syms {
			kind := symbolKind(s.Kind)
			if local && (kind == "var" || kind == "const") || len(out) >= maxSymbols {
				continue // a function's own variables only bury the rest
			}
			at, detail := s.SelectionRange.Start, ""
			if s.Location != nil {
				at, detail = s.Location.Range.Start, s.ContainerName
			}
			col := 1
			if at.Line >= 0 && at.Line < len(lines) {
				col = lineByte(lines[at.Line], at.Character) + 1
			}
			out = append(out, editorx.Symbol{Name: s.Name, Kind: kind, Detail: detail, File: file, Line: at.Line + 1, Col: col, Level: level})
			add(s.Children, level+1, local || kind == "func" || kind == "method")
		}
	}
	add(list[documentSymbol](raw), 1, false)
	return out, nil
}

// symbolKind is editorx's word for a SymbolKind.
func symbolKind(k int) string {
	switch k {
	case 2, 3, 4:
		return "module"
	case 5:
		return "class"
	case 6, 9:
		return "method"
	case 7, 8:
		return "field"
	case 10:
		return "enum"
	case 11:
		return "interface"
	case 12:
		return "func"
	case 13:
		return "var"
	case 14, 22:
		return "const"
	case 23:
		return "struct"
	case 26:
		return "type"
	}
	return ""
}
