package jsonschema

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// Suggestion is something that may be written at a place.
type Suggestion struct {
	Label  string
	Detail string // its type, for a name
	Doc    string
	Insert string
	Name   bool // the name of a member, rather than a value
}

// step is a way into a value: a member's name, or an item's place.
type step struct {
	name  string
	index int
	array bool
}

// spot is where in a text an offset is.
type spot struct {
	path []step // to the value there, or to the object a name is written in
	name bool   // a name is written there
	in   bool   // within a string, whose text starts at from
	from int
	open int // where the innermost object opens, -1 for none
}

// locate reads text up to at.
func locate(text string, at int) (spot, bool) {
	type frame struct {
		array  bool
		open   int
		key    string
		index  int
		values bool // after a colon
		full   bool // a value is written, and no comma after it
	}
	var st []frame
	i := 0
	var sp spot
	sp.open = -1
	for {
		j := skipSpace(text, i)
		if j > at || j == at && j >= len(text) {
			if j > at && insideComment(text, i, at) {
				return sp, false
			}
			break
		}
		if j == at {
			break
		}
		i = j
		if i >= len(text) {
			break
		}
		switch text[i] {
		case '{', '[':
			st = append(st, frame{array: text[i] == '[', open: i})
			i++
		case '}', ']':
			if len(st) > 0 {
				st = st[:len(st)-1]
			}
			if n := len(st); n > 0 {
				st[n-1].full = true
			}
			i++
		case ',':
			if n := len(st); n > 0 {
				st[n-1].index++
				st[n-1].values, st[n-1].full, st[n-1].key = false, false, ""
			}
			i++
		case ':':
			if n := len(st); n > 0 {
				st[n-1].values, st[n-1].full = true, false
			}
			i++
		case '"':
			end, closed := stringEnd(text, i)
			if at > i && (at < end || at == end && !closed) {
				sp.in, sp.from = true, i+1
				i = at
				break
			}
			if n := len(st); n > 0 && !st[n-1].array && !st[n-1].values {
				p := &parser{s: text, i: i}
				st[n-1].key = p.quoted()
			}
			if n := len(st); n > 0 {
				st[n-1].full = true // a name is followed by a colon
			}
			i = end
		default:
			to := i + 1
			for to < len(text) && !strings.ContainsRune(" \t\r\n,:{}[]\"/", rune(text[to])) {
				to++
			}
			if at <= to {
				sp.from = i
				i = at
				break
			}
			if n := len(st); n > 0 {
				st[n-1].full = true
			}
			i = to
		}
		if i == at && (sp.in || sp.from > 0) {
			break
		}
	}
	if !sp.in && sp.from == 0 {
		if n := len(st); n > 0 && st[n-1].full {
			return sp, false
		}
		sp.from = at
	}
	for k, f := range st {
		last := k == len(st)-1
		switch {
		case f.array:
			sp.path = append(sp.path, step{index: f.index, array: true})
		case last && !f.values:
			sp.name = true
		default:
			sp.path = append(sp.path, step{name: f.key})
		}
		if !f.array {
			sp.open = f.open
		}
	}
	return sp, true
}

func insideComment(text string, from, at int) bool {
	s := text[from:at]
	return strings.Contains(s, "//") && !strings.Contains(s[strings.LastIndex(s, "//"):], "\n") || strings.LastIndex(s, "/*") > strings.LastIndex(s, "*/")
}

// objectAt is the object that opens at at.
func objectAt(n *Node, at int) *Node {
	if n == nil || n.Start > at || n.End <= at {
		return nil
	}
	if n.Kind == Object && n.Start == at {
		return n
	}
	for _, m := range n.Members {
		if f := objectAt(m.Value, at); f != nil {
			return f
		}
	}
	for _, x := range n.Items {
		if f := objectAt(x, at); f != nil {
			return f
		}
	}
	return nil
}

// all are the schemas that say something of the value at p: it, what it
// refers to, and what it is put together from.
func (s *Schema) all(p *place, out []*place, depth int) []*place {
	if p == nil || p.node.Kind != Object || depth > 20 || len(out) > 200 ||
		slices.ContainsFunc(out, func(x *place) bool { return x.node == p.node }) {
		return out
	}
	out = append(out, p)
	c := checker{s: s}
	if ref := p.node.Get("$ref").text(); ref != "" {
		out = s.all(s.target(p, ref), out, depth+1)
	}
	if ref := p.node.Get("$dynamicRef").text(); ref != "" {
		out = s.all(s.dynamic(p, ref), out, depth+1)
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		if list := p.node.Get(key); list != nil {
			for _, x := range list.Items {
				out = s.all(c.at(p, x), out, depth+1)
			}
		}
	}
	for _, key := range []string{"then", "else"} {
		if x := p.node.Get(key); x != nil {
			out = s.all(c.at(p, x), out, depth+1)
		}
	}
	return out
}

// along are the schemas of the value that path leads to.
func (s *Schema) along(path []step) []*place {
	c := checker{s: s}
	at := s.all(s.root, nil, 0)
	for _, st := range path {
		var next []*place
		for _, p := range at {
			if st.array {
				if x := itemSchema(p.node, st.index); x != nil {
					next = s.all(c.at(p, x), next, 0)
				}
				continue
			}
			ms := s.member(p.node, st.name)
			if more := p.node.Get("additionalProperties"); len(ms) == 0 && more != nil {
				ms = []*Node{more}
			}
			for _, x := range ms {
				next = s.all(c.at(p, x), next, 0)
			}
		}
		at = next
	}
	return at
}

// Complete says what may be written at offset at of text: start is where
// what it replaces starts.
func (s *Schema) Complete(text string, at int) (start int, out []Suggestion) {
	sp, ok := locate(text, at)
	if !ok {
		return at, nil
	}
	// A string typed to its end has its closing quote already.
	closed := sp.in && at < len(text) && text[at] == '"'
	if sp.in {
		if end, done := stringEnd(text, sp.from-1); done && end-1 > at {
			closed = true
		}
	}
	written := func(s string) string {
		q := quote(s)
		switch {
		case !sp.in:
			return q
		case closed:
			return q[1 : len(q)-1]
		}
		return q[1:]
	}
	add := func(x Suggestion) {
		if !slices.ContainsFunc(out, func(y Suggestion) bool { return y.Label == x.Label }) {
			out = append(out, x)
		}
	}
	if sp.name {
		root, _ := Parse(text)
		here := objectAt(root, sp.open)
		colon := false
		if i := skipSpace(text, wordEnd(text, at, sp)); i < len(text) && text[i] == ':' {
			colon = true
		}
		for _, p := range s.along(sp.path) {
			props := p.node.Get("properties")
			if props == nil || props.Kind != Object {
				continue
			}
			for _, m := range props.Members {
				if has := here.Get(m.Name); has != nil && !nameAt(here, m.Name, at) {
					continue
				}
				x := Suggestion{Label: m.Name, Name: true, Insert: written(m.Name)}
				x.Detail, x.Doc = s.about(p, m.Value)
				if !colon && !closed {
					x.Insert += ": "
				}
				add(x)
			}
		}
		return sp.from, out
	}
	value := func(v *Node, doc string) {
		switch v.Kind {
		case String:
			add(Suggestion{Label: v.Str, Insert: written(v.Str), Doc: doc})
		case Number, Bool, Null:
			if !sp.in {
				add(Suggestion{Label: canon(v), Insert: canon(v), Doc: doc})
			}
		}
	}
	for _, p := range s.along(sp.path) {
		if e := p.node.Get("enum"); e != nil {
			docs := p.node.Get("enumDescriptions")
			if docs == nil {
				docs = p.node.Get("markdownEnumDescriptions")
			}
			for i, v := range e.Items {
				doc := ""
				if docs != nil && i < len(docs.Items) {
					doc = docs.Items[i].text()
				}
				value(v, doc)
			}
		}
		if k := p.node.Get("const"); k != nil {
			value(k, "")
		}
		if t := p.node.Get("type"); t != nil && typed(&Node{Kind: Bool}, t) && !sp.in {
			add(Suggestion{Label: "true", Insert: "true"})
			add(Suggestion{Label: "false", Insert: "false"})
		}
		if d := p.node.Get("default"); d != nil {
			value(d, "")
		}
		if ex := p.node.Get("examples"); ex != nil {
			for _, v := range ex.Items {
				value(v, "")
			}
		}
	}
	return sp.from, out
}

// wordEnd is where what is being written at at ends.
func wordEnd(text string, at int, sp spot) int {
	if sp.in {
		end, _ := stringEnd(text, sp.from-1)
		return end
	}
	for at < len(text) && !strings.ContainsRune(" \t\r\n,:{}[]\"/", rune(text[at])) {
		at++
	}
	return at
}

func nameAt(n *Node, name string, at int) bool {
	return slices.ContainsFunc(n.Members, func(m Member) bool { return m.Name == name && m.Start <= at && at <= m.End })
}

// about is the type and the description of a schema.
func (s *Schema) about(p *place, n *Node) (kind, doc string) {
	c := checker{s: s}
	for _, x := range s.all(c.at(p, n), nil, 0) {
		if doc == "" {
			for _, key := range []string{"description", "markdownDescription", "title"} {
				if doc = x.node.Get(key).text(); doc != "" {
					break
				}
			}
		}
		if kind == "" {
			if t := x.node.Get("type"); t != nil {
				kind = typeNames(t)
			}
		}
	}
	return kind, doc
}

// Hover is what the schema says of the name or value at offset at, with the
// range of the text it says it of.
func (s *Schema) Hover(root *Node, at int) (start, end int, title, kind, doc string) {
	var path []step
	n := root
	for n != nil {
		var next *Node
		switch n.Kind {
		case Object:
			for _, m := range n.Members {
				if at >= m.Start && at < m.End || m.Value != nil && at >= m.Value.Start && at < m.Value.End {
					path = append(path, step{name: m.Name})
					start, end, title, next = m.Start, m.End, m.Name, m.Value
					if at < m.End {
						next = nil
					} else {
						start, end = m.Value.Start, m.Value.End
					}
					break
				}
			}
		case Array:
			for i, x := range n.Items {
				if at >= x.Start && at < x.End {
					path = append(path, step{index: i, array: true})
					start, end, next = x.Start, x.End, x
					break
				}
			}
		}
		n = next
	}
	if len(path) == 0 || end-start > 4096 {
		return 0, 0, "", "", ""
	}
	for _, p := range s.along(path) {
		k, d := s.about(p, p.node)
		if kind == "" {
			kind = k
		}
		if doc == "" {
			doc = d
		}
	}
	return start, end, title, kind, doc
}

// quote writes s as JSON does, without escaping for HTML.
func quote(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}
