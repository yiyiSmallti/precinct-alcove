// Package jsonschema checks JSON against the JSON Schema it names in
// $schema, and says what may be written where, by places in the text. It
// reads drafts 4 to 2020-12 as far as editing needs; what it does not know
// (unevaluatedProperties, format, vocabularies) it lets pass.
package jsonschema

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Kind uint8

const (
	Missing Kind = iota // a value that is not written yet
	Null
	Bool
	Number
	String
	Array
	Object
)

// Node is a value of a JSON text, at bytes Start to End.
type Node struct {
	Kind       Kind
	Start, End int
	Str        string // a String's value, a Number as written
	Num        float64
	Bool       bool
	Items      []*Node
	Members    []Member
}

// Member is a name and its value in an Object.
type Member struct {
	Name       string
	Start, End int // of the name, with its quotes
	Value      *Node
}

// Get is the member called name, nil when there is none.
func (n *Node) Get(name string) *Node {
	if n == nil || n.Kind != Object {
		return nil
	}
	// The last one counts, as JSON.parse has it.
	for i := len(n.Members) - 1; i >= 0; i-- {
		if n.Members[i].Name == name {
			return n.Members[i].Value
		}
	}
	return nil
}

func (n *Node) text() string {
	if n == nil || n.Kind != String {
		return ""
	}
	return n.Str
}

// maxDepth bounds how deep a text nests.
const maxDepth = 200

// Parse reads text, with comments and trailing commas as JSONC has them. It
// reads on past mistakes, as a text being typed has them, and reports
// whether there were any.
func Parse(text string) (root *Node, ok bool) {
	p := &parser{s: text, ok: true}
	p.space()
	root = p.value(0)
	p.space()
	return root, p.ok && p.i >= len(text) && root.Kind != Missing
}

type parser struct {
	s  string
	i  int
	ok bool
}

func (p *parser) space() { p.i = skipSpace(p.s, p.i) }

// skipSpace is where what is not space or a comment starts, from i on.
func skipSpace(s string, i int) int {
	for i < len(s) {
		switch {
		case s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r':
			i++
		case strings.HasPrefix(s[i:], "\ufeff"):
			i += len("\ufeff")
		case strings.HasPrefix(s[i:], "//"):
			n := strings.IndexByte(s[i:], '\n')
			if n < 0 {
				return len(s)
			}
			i += n
		case strings.HasPrefix(s[i:], "/*"):
			n := strings.Index(s[i+2:], "*/")
			if n < 0 {
				return len(s)
			}
			i += n + 4
		default:
			return i
		}
	}
	return i
}

func (p *parser) value(depth int) *Node {
	n := &Node{Start: p.i, End: p.i}
	if p.i >= len(p.s) || depth > maxDepth {
		p.ok, p.i = false, len(p.s)
		return n
	}
	switch c := p.s[p.i]; {
	case c == '{':
		p.object(n, depth)
	case c == '[':
		p.array(n, depth)
	case c == '"':
		n.Kind, n.Str = String, p.quoted()
	default:
		to := p.i
		for to < len(p.s) && !strings.ContainsRune(" \t\r\n,:{}[]\"/", rune(p.s[to])) {
			to++
		}
		word := p.s[p.i:to]
		p.i = to
		switch {
		case word == "null":
			n.Kind = Null
		case word == "true", word == "false":
			n.Kind, n.Bool = Bool, word == "true"
		case json.Valid([]byte(word)):
			n.Kind, n.Str = Number, word
			n.Num, _ = strconv.ParseFloat(word, 64)
		default:
			p.ok = false
		}
	}
	n.End = p.i
	return n
}

func (p *parser) object(n *Node, depth int) {
	n.Kind = Object
	p.i++
	for {
		p.space()
		if p.i >= len(p.s) {
			p.ok = false
			return
		}
		switch p.s[p.i] {
		case '}':
			p.i++
			return
		case ',':
			// Between members, and after the last.
			p.i++
			continue
		case ']':
			p.ok = false // the object was not closed
			return
		case '"':
		default:
			p.ok = false
			p.i += max(1, len(firstRune(p.s[p.i:])))
			continue
		}
		m := Member{Start: p.i}
		m.Name = p.quoted()
		m.End = p.i
		p.space()
		if p.i < len(p.s) && p.s[p.i] == ':' {
			p.i++
			p.space()
			m.Value = p.value(depth + 1)
		} else {
			p.ok = false
			m.Value = &Node{Start: p.i, End: p.i}
		}
		n.Members = append(n.Members, m)
	}
}

func (p *parser) array(n *Node, depth int) {
	n.Kind = Array
	p.i++
	for {
		p.space()
		if p.i >= len(p.s) {
			p.ok = false
			return
		}
		switch p.s[p.i] {
		case ']':
			p.i++
			return
		case ',':
			p.i++
			continue
		case '}':
			p.ok = false
			return
		}
		was := p.i
		n.Items = append(n.Items, p.value(depth+1))
		if p.i == was {
			p.ok = false
			p.i += max(1, len(firstRune(p.s[p.i:])))
		}
	}
}

func firstRune(s string) string {
	_, n := utf8.DecodeRuneInString(s)
	return s[:n]
}

// quoted reads the string at i. One that is not closed ends with its line.
func (p *parser) quoted() string {
	end, closed := stringEnd(p.s, p.i)
	raw := p.s[p.i:end]
	p.i = end
	if !closed {
		p.ok = false
		return strings.TrimPrefix(raw, `"`)
	}
	var out string
	if json.Unmarshal([]byte(raw), &out) != nil {
		p.ok = false
		return raw[1 : len(raw)-1]
	}
	return out
}

// stringEnd is where the string that opens at i ends, after its quote.
func stringEnd(s string, i int) (end int, closed bool) {
	for i++; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1, true
		case '\n':
			return i, false
		}
	}
	return len(s), false
}
