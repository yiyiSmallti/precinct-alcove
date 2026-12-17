package jsonschema

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// What is wrong with a value. Problem.Args say more, as each tells.
type Code uint8

const (
	WrongType     Code = iota // the types it may be, with "/" between
	NotInEnum                 // what it may be, as JSON
	NotConst                  // what it must be, as JSON
	MissingName               // the member it lacks
	UnknownName               // the member that may not be there
	BadName                   // the member's name
	TooSmall                  // the least it may be
	TooLarge                  // the most
	NotMultiple               // of what
	TooShort                  // the fewest characters
	TooLong                   // the most
	NotMatching               // the pattern
	TooFewItems               // the fewest
	TooManyItems              // the most
	NotUnique                 //
	NoItemMatches             //
	TooFewNames               // the fewest
	TooManyNames              // the most
	Forbidden                 // nothing may be here
	MatchesNone               //
	MatchesMany               //
	Deprecated                // only a hint
)

// Problem is a mistake at bytes Start to End of the text.
type Problem struct {
	Start, End int
	Code       Code
	Arg        string
}

const (
	maxProblems = 500
	maxSteps    = 400_000 // what checking one text may take
)

type checker struct {
	s     *Schema
	steps int
}

// Check finds what is wrong with a text by the schema.
func (s *Schema) Check(root *Node) []Problem {
	c := &checker{s: s}
	out := c.check(root, s.root, 0)
	slices.SortStableFunc(out, func(a, b Problem) int { return cmp.Compare(a.Start, b.Start) })
	out = slices.Compact(out)
	return out[:min(len(out), maxProblems)]
}

func (c *checker) at(p *place, n *Node) *place {
	base := p.base
	if id := n.Get("$id").text(); id != "" && n != p.node && !strings.HasPrefix(id, "#") {
		if u, err := join(base, id); err == nil {
			base, _, _ = strings.Cut(u, "#")
		}
	}
	return &place{n, base, p.doc}
}

// target is what a reference leads to, nil when it is not here.
func (s *Schema) target(p *place, ref string) *place {
	u, err := join(p.base, ref)
	if err != nil {
		return nil
	}
	return s.find(u, p)
}

// dynamic is what $dynamicRef leads to: the outermost schema with the
// anchor, which is taken to be the one the text names.
func (s *Schema) dynamic(p *place, ref string) *place {
	to := s.target(p, ref)
	if _, name, _ := strings.Cut(ref, "#"); to != nil && name != "" && to.node.Get("$dynamicAnchor").text() == name &&
		s.root.node.Get("$dynamicAnchor").text() == name {
		return s.root
	}
	return to
}

func (c *checker) check(v *Node, p *place, depth int) (out []Problem) {
	if c.steps++; v == nil || p == nil || v.Kind == Missing || depth > 4*maxDepth || c.steps > maxSteps {
		return nil
	}
	sc := p.node
	bad := func(n *Node, code Code, arg string) { out = append(out, Problem{n.Start, n.End, code, arg}) }
	if sc.Kind == Bool {
		if !sc.Bool {
			bad(v, Forbidden, "")
		}
		return out
	}
	if sc.Kind != Object {
		return nil
	}
	sub := func(v, schema *Node) []Problem { return c.check(v, c.at(p, schema), depth+1) }
	fits := func(schema *Node) bool { return !wrong(sub(v, schema)) }

	if ref := sc.Get("$ref").text(); ref != "" {
		out = append(out, c.check(v, c.s.target(p, ref), depth+1)...)
	}
	if ref := sc.Get("$dynamicRef").text(); ref != "" {
		out = append(out, c.check(v, c.s.dynamic(p, ref), depth+1)...)
	}
	if t := sc.Get("type"); t != nil && !typed(v, t) {
		// What follows would only say it again.
		return append(out, Problem{v.Start, v.End, WrongType, typeNames(t)})
	}
	if e := sc.Get("enum"); e != nil && e.Kind == Array {
		if !slices.ContainsFunc(e.Items, func(x *Node) bool { return same(x, v) }) {
			var names []string
			for _, x := range e.Items[:min(len(e.Items), 8)] {
				names = append(names, canon(x))
			}
			if len(e.Items) > 8 {
				names = append(names, "…")
			}
			bad(v, NotInEnum, strings.Join(names, ", "))
		}
	}
	if k := sc.Get("const"); k != nil && !same(k, v) {
		bad(v, NotConst, canon(k))
	}
	limit := func(name string, over func(limit float64) bool, code Code) {
		if l := sc.Get(name); l != nil && l.Kind == Number && over(l.Num) {
			bad(v, code, l.Str)
		}
	}
	switch v.Kind {
	case Number:
		strict := func(name string) bool { x := sc.Get(name); return x != nil && x.Kind == Bool && x.Bool } // draft 4
		limit("minimum", func(l float64) bool { return v.Num < l || strict("exclusiveMinimum") && v.Num == l }, TooSmall)
		limit("maximum", func(l float64) bool { return v.Num > l || strict("exclusiveMaximum") && v.Num == l }, TooLarge)
		limit("exclusiveMinimum", func(l float64) bool { return v.Num <= l }, TooSmall)
		limit("exclusiveMaximum", func(l float64) bool { return v.Num >= l }, TooLarge)
		limit("multipleOf", func(l float64) bool {
			q := v.Num / l
			return l > 0 && !math.IsInf(q, 0) && math.Abs(q-math.Round(q)) > 1e-9*math.Max(1, math.Abs(q))
		}, NotMultiple)
	case String:
		n := float64(utf8.RuneCountInString(v.Str))
		limit("minLength", func(l float64) bool { return n < l }, TooShort)
		limit("maxLength", func(l float64) bool { return n > l }, TooLong)
		if x := sc.Get("pattern"); x.text() != "" && !c.s.re.match(x.Str, v.Str) {
			bad(v, NotMatching, x.Str)
		}
	case Array:
		n := float64(len(v.Items))
		limit("minItems", func(l float64) bool { return n < l }, TooFewItems)
		limit("maxItems", func(l float64) bool { return n > l }, TooManyItems)
		if u := sc.Get("uniqueItems"); u != nil && u.Kind == Bool && u.Bool {
			seen := map[string]bool{}
			for _, x := range v.Items {
				k := canon(x)
				if seen[k] {
					bad(x, NotUnique, "")
				}
				seen[k] = true
			}
		}
		for i, x := range v.Items {
			if is := itemSchema(sc, i); is != nil {
				out = append(out, sub(x, is)...)
			}
		}
		if k := sc.Get("contains"); k != nil {
			count := 0.0
			for _, x := range v.Items {
				if !wrong(sub(x, k)) {
					count++
				}
			}
			least := 1.0
			if m := sc.Get("minContains"); m != nil && m.Kind == Number {
				least = m.Num
			}
			if m := sc.Get("maxContains"); count < least || m != nil && m.Kind == Number && count > m.Num {
				bad(v, NoItemMatches, "")
			}
		}
	case Object:
		out = append(out, c.object(v, p, depth)...)
	}

	if all := sc.Get("allOf"); all != nil {
		for _, x := range all.Items {
			out = append(out, sub(v, x)...)
		}
	}
	if anyOf := sc.Get("anyOf"); anyOf != nil && len(anyOf.Items) > 0 {
		out = append(out, c.oneOf(v, p, anyOf.Items, false, depth)...)
	}
	if one := sc.Get("oneOf"); one != nil && len(one.Items) > 0 {
		out = append(out, c.oneOf(v, p, one.Items, true, depth)...)
	}
	if not := sc.Get("not"); not != nil && fits(not) {
		bad(v, Forbidden, "")
	}
	if cond := sc.Get("if"); cond != nil {
		branch := sc.Get("else")
		if fits(cond) {
			branch = sc.Get("then")
		}
		if branch != nil {
			out = append(out, sub(v, branch)...)
		}
	}
	return out
}

// itemSchema is the schema of item i of an array of sc, nil for none.
func itemSchema(sc *Node, i int) *Node {
	items := sc.Get("items")
	list := sc.Get("prefixItems")
	rest := items
	if list == nil && items != nil && items.Kind == Array {
		list, rest = items, sc.Get("additionalItems")
	}
	if list != nil && i < len(list.Items) {
		return list.Items[i]
	}
	return rest
}

func (c *checker) object(v *Node, p *place, depth int) (out []Problem) {
	sc := p.node
	sub := func(v, schema *Node) []Problem { return c.check(v, c.at(p, schema), depth+1) }
	names := float64(len(v.Members))
	if l := sc.Get("minProperties"); l != nil && l.Kind == Number && names < l.Num {
		out = append(out, Problem{v.Start, v.Start + 1, TooFewNames, l.Str})
	}
	if l := sc.Get("maxProperties"); l != nil && l.Kind == Number && names > l.Num {
		out = append(out, Problem{v.Start, v.Start + 1, TooManyNames, l.Str})
	}
	need := func(list *Node) {
		if list == nil || list.Kind != Array {
			return
		}
		for _, r := range list.Items {
			if r.Kind == String && v.Get(r.Str) == nil {
				// On the brace: the whole object underlined says nothing.
				out = append(out, Problem{v.Start, v.Start + 1, MissingName, r.Str})
			}
		}
	}
	need(sc.Get("required"))
	more := sc.Get("additionalProperties")
	for _, m := range v.Members {
		name := &Node{Kind: String, Str: m.Name, Start: m.Start, End: m.End}
		if pn := sc.Get("propertyNames"); pn != nil && wrong(sub(name, pn)) {
			out = append(out, Problem{m.Start, m.End, BadName, m.Name})
		}
		known := false
		for _, ms := range c.s.member(sc, m.Name) {
			known = true
			if d := ms.Get("deprecated"); d != nil && d.Bool || ms.Get("deprecationMessage").text() != "" {
				out = append(out, Problem{m.Start, m.End, Deprecated, m.Name})
			}
			out = append(out, sub(m.Value, ms)...)
		}
		if !known && more != nil && m.Name != "$schema" {
			if more.Kind == Bool && !more.Bool {
				out = append(out, Problem{m.Start, m.End, UnknownName, m.Name})
			} else {
				out = append(out, sub(m.Value, more)...)
			}
		}
	}
	for _, key := range []string{"dependentRequired", "dependentSchemas", "dependencies"} {
		if deps := sc.Get(key); deps != nil && deps.Kind == Object {
			for _, d := range deps.Members {
				if v.Get(d.Name) == nil {
					continue
				}
				if d.Value.Kind == Array {
					need(d.Value)
				} else {
					out = append(out, sub(v, d.Value)...)
				}
			}
		}
	}
	return out
}

// member are the schemas sc itself has for a member.
func (s *Schema) member(sc *Node, name string) []*Node {
	var out []*Node
	if m := sc.Get("properties").Get(name); m != nil {
		out = append(out, m)
	}
	if pats := sc.Get("patternProperties"); pats != nil && pats.Kind == Object {
		for _, m := range pats.Members {
			if s.re.match(m.Name, name) {
				out = append(out, m.Value)
			}
		}
	}
	return out
}

// oneOf checks v by any of list, or exactly one, and says what is wrong by
// the one it comes closest to.
func (c *checker) oneOf(v *Node, p *place, list []*Node, exact bool, depth int) []Problem {
	var best []Problem
	fit := 0
	for i, x := range list {
		got := c.check(v, c.at(p, x), depth+1)
		if !wrong(got) {
			if fit++; fit == 1 {
				best = got // its hints
			}
			if !exact {
				return got
			}
			continue
		}
		if fit == 0 && (i == 0 || closer(got, best, v)) {
			best = got
		}
	}
	switch {
	case fit > 1:
		return []Problem{{v.Start, v.End, MatchesMany, ""}}
	case fit == 1:
		return best
	}
	// Several kinds of value, none of which it is.
	if onlyTypes(best, v) {
		var types []string
		for _, x := range list {
			if t := c.resolved(c.at(p, x)).Get("type"); t != nil {
				for name := range strings.SplitSeq(typeNames(t), "/") {
					if !slices.Contains(types, name) {
						types = append(types, name)
					}
				}
			}
		}
		if len(types) > 0 {
			return []Problem{{v.Start, v.End, WrongType, strings.Join(types, "/")}}
		}
		return []Problem{{v.Start, v.End, MatchesNone, ""}}
	}
	return best
}

func (c *checker) resolved(p *place) *Node {
	for range 20 {
		ref := p.node.Get("$ref").text()
		if ref == "" {
			break
		}
		to := c.s.target(p, ref)
		if to == nil {
			break
		}
		p = to
	}
	return p.node
}

func onlyTypes(ps []Problem, v *Node) bool {
	return slices.ContainsFunc(ps, func(p Problem) bool { return p.Code == WrongType && p.Start == v.Start && p.End == v.End })
}

// closer reports whether a fits v better than b: it has the right kind of
// value, and then fewer mistakes.
func closer(a, b []Problem, v *Node) bool {
	if x, y := onlyTypes(a, v), onlyTypes(b, v); x != y {
		return y
	}
	// A member that names the variant, as "type": "file", decides.
	tag := func(ps []Problem) bool {
		return slices.ContainsFunc(ps, func(p Problem) bool { return p.Code == NotConst || p.Code == NotInEnum })
	}
	if x, y := tag(a), tag(b); x != y {
		return y
	}
	return len(a) < len(b)
}

func wrong(ps []Problem) bool {
	return slices.ContainsFunc(ps, func(p Problem) bool { return p.Code != Deprecated })
}

func typed(v, t *Node) bool {
	if t.Kind == Array {
		return slices.ContainsFunc(t.Items, func(x *Node) bool { return typed(v, x) })
	}
	switch t.text() {
	case "null":
		return v.Kind == Null
	case "boolean":
		return v.Kind == Bool
	case "number":
		return v.Kind == Number
	case "integer":
		return v.Kind == Number && v.Num == math.Trunc(v.Num)
	case "string":
		return v.Kind == String
	case "array":
		return v.Kind == Array
	case "object":
		return v.Kind == Object
	}
	return true
}

func typeNames(t *Node) string {
	if t.Kind != Array {
		return t.text()
	}
	var out []string
	for _, x := range t.Items {
		out = append(out, x.text())
	}
	return strings.Join(out, "/")
}

func same(a, b *Node) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case String:
		return a.Str == b.Str
	case Number:
		return a.Num == b.Num
	case Bool:
		return a.Bool == b.Bool
	}
	return canon(a) == canon(b)
}

// canon writes a value so that equal ones read the same.
func canon(n *Node) string {
	var b strings.Builder
	var write func(n *Node)
	write = func(n *Node) {
		switch n.Kind {
		case Null:
			b.WriteString("null")
		case Bool:
			b.WriteString(strconv.FormatBool(n.Bool))
		case Number:
			b.WriteString(strconv.FormatFloat(n.Num, 'g', -1, 64))
		case String:
			b.WriteString(quote(n.Str))
		case Array:
			b.WriteByte('[')
			for i, x := range n.Items {
				if i > 0 {
					b.WriteByte(',')
				}
				write(x)
			}
			b.WriteByte(']')
		case Object:
			ms := slices.Clone(n.Members)
			sort.SliceStable(ms, func(i, j int) bool { return ms[i].Name < ms[j].Name })
			b.WriteByte('{')
			for i, m := range ms {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(quote(m.Name))
				b.WriteByte(':')
				write(m.Value)
			}
			b.WriteByte('}')
		}
	}
	write(n)
	return b.String()
}

// patterns are the expressions of a schema, made once; it may be asked from
// more than one goroutine. One that Go cannot read, as with a look ahead,
// matches everything.
type patterns struct{ made sync.Map }

func (p *patterns) match(expr, s string) bool {
	re, ok := p.made.Load(expr)
	if !ok {
		x, _ := regexp.Compile(expr)
		re, _ = p.made.LoadOrStore(expr, x)
	}
	x := re.(*regexp.Regexp)
	return x == nil || x.MatchString(s)
}
