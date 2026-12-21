package smartui

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Safe, bounded expression evaluator and template interpolator for Smart UI
// reactive formulas (e.g., calculators, budget planners, unit converters).
// No reflection, no arbitrary code execution, bounded token/step count.

const maxEvalSteps = 256

type exprTokenKind int

const (
	tokEOF exprTokenKind = iota
	tokNumber
	tokString
	tokIdent
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokPercent
	tokCaret
	tokLParen
	tokRParen
	tokComma
	tokQuestion
	tokColon
	tokEq
	tokNeq
	tokLt
	tokLte
	tokGt
	tokGte
	tokAnd
	tokOr
	tokBang
)

type exprToken struct {
	kind exprTokenKind
	text string
	num  float64
}

func tokenizeExpr(src string) ([]exprToken, error) {
	var toks []exprToken
	i := 0
	n := len(src)
	for i < n {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if (ch >= '0' && ch <= '9') || (ch == '.' && i+1 < n && src[i+1] >= '0' && src[i+1] <= '9') {
			start := i
			hasDot := false
			for i < n && ((src[i] >= '0' && src[i] <= '9') || (src[i] == '.' && !hasDot)) {
				if src[i] == '.' {
					hasDot = true
				}
				i++
			}
			v, err := strconv.ParseFloat(src[start:i], 64)
			if err != nil {
				return nil, err
			}
			toks = append(toks, exprToken{kind: tokNumber, text: src[start:i], num: v})
			continue
		}
		if ch == '\'' || ch == '"' {
			quote := ch
			i++
			var sb strings.Builder
			for i < n && src[i] != quote {
				if src[i] == '\\' && i+1 < n {
					i++
				}
				sb.WriteByte(src[i])
				i++
			}
			if i >= n {
				return nil, errors.New("unterminated string")
			}
			i++
			toks = append(toks, exprToken{kind: tokString, text: sb.String()})
			continue
		}
		if ch == '_' || unicode.IsLetter(rune(ch)) {
			start := i
			for i < n && (src[i] == '_' || src[i] == '.' || unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i]))) {
				i++
			}
			toks = append(toks, exprToken{kind: tokIdent, text: src[start:i]})
			continue
		}
		two := ""
		if i+1 < n {
			two = src[i : i+2]
		}
		switch two {
		case "==":
			toks = append(toks, exprToken{kind: tokEq, text: two})
			i += 2
			continue
		case "!=":
			toks = append(toks, exprToken{kind: tokNeq, text: two})
			i += 2
			continue
		case "<=":
			toks = append(toks, exprToken{kind: tokLte, text: two})
			i += 2
			continue
		case ">=":
			toks = append(toks, exprToken{kind: tokGte, text: two})
			i += 2
			continue
		case "&&":
			toks = append(toks, exprToken{kind: tokAnd, text: two})
			i += 2
			continue
		case "||":
			toks = append(toks, exprToken{kind: tokOr, text: two})
			i += 2
			continue
		}
		switch ch {
		case '+':
			toks = append(toks, exprToken{kind: tokPlus, text: "+"})
		case '-':
			toks = append(toks, exprToken{kind: tokMinus, text: "-"})
		case '*':
			toks = append(toks, exprToken{kind: tokStar, text: "*"})
		case '/':
			toks = append(toks, exprToken{kind: tokSlash, text: "/"})
		case '%':
			toks = append(toks, exprToken{kind: tokPercent, text: "%"})
		case '^':
			toks = append(toks, exprToken{kind: tokCaret, text: "^"})
		case '(':
			toks = append(toks, exprToken{kind: tokLParen, text: "("})
		case ')':
			toks = append(toks, exprToken{kind: tokRParen, text: ")"})
		case ',':
			toks = append(toks, exprToken{kind: tokComma, text: ","})
		case '?':
			toks = append(toks, exprToken{kind: tokQuestion, text: "?"})
		case ':':
			toks = append(toks, exprToken{kind: tokColon, text: ":"})
		case '<':
			toks = append(toks, exprToken{kind: tokLt, text: "<"})
		case '>':
			toks = append(toks, exprToken{kind: tokGt, text: ">"})
		case '!':
			toks = append(toks, exprToken{kind: tokBang, text: "!"})
		default:
			return nil, fmt.Errorf("unexpected character %q", ch)
		}
		i++
	}
	toks = append(toks, exprToken{kind: tokEOF})
	return toks, nil
}

type exprParser struct {
	toks  []exprToken
	pos   int
	env   map[string]any
	steps int
}

// Eval evaluates expr against env, returning float64, string, or bool.
func Eval(expr string, env map[string]any) (any, error) {
	if len(expr) > maxExprLen {
		return nil, errors.New("expression too long")
	}
	toks, err := tokenizeExpr(expr)
	if err != nil {
		return nil, err
	}
	p := &exprParser{toks: toks, env: env}
	val, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q", p.peek().text)
	}
	return val, nil
}

func (p *exprParser) step() error {
	p.steps++
	if p.steps > maxEvalSteps {
		return errors.New("expression step limit exceeded")
	}
	return nil
}

func (p *exprParser) peek() exprToken {
	if p.pos >= len(p.toks) {
		return exprToken{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *exprParser) next() exprToken {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *exprParser) parseTernary() (any, error) {
	if err := p.step(); err != nil {
		return nil, err
	}
	cond, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokQuestion {
		return cond, nil
	}
	p.next()
	thenVal, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokColon {
		return nil, errors.New("expected ':' in ternary expression")
	}
	p.next()
	elseVal, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	if asBool(cond) {
		return thenVal, nil
	}
	return elseVal, nil
}

func (p *exprParser) parseOr() (any, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = asBool(left) || asBool(right)
	}
	return left, nil
}

func (p *exprParser) parseAnd() (any, error) {
	left, err := p.parseCompare()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseCompare()
		if err != nil {
			return nil, err
		}
		left = asBool(left) && asBool(right)
	}
	return left, nil
}

func (p *exprParser) parseCompare() (any, error) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for {
		k := p.peek().kind
		if k != tokEq && k != tokNeq && k != tokLt && k != tokLte && k != tokGt && k != tokGte {
			return left, nil
		}
		p.next()
		right, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		switch k {
		case tokEq:
			left = equalValues(left, right)
		case tokNeq:
			left = !equalValues(left, right)
		case tokLt:
			left = asFloat(left) < asFloat(right)
		case tokLte:
			left = asFloat(left) <= asFloat(right)
		case tokGt:
			left = asFloat(left) > asFloat(right)
		case tokGte:
			left = asFloat(left) >= asFloat(right)
		}
	}
}

func (p *exprParser) parseAdd() (any, error) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		op := p.next().kind
		right, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		if op == tokPlus {
			if _, ls := left.(string); ls {
				left = formatRaw(left) + formatRaw(right)
				continue
			}
			if _, rs := right.(string); rs {
				left = formatRaw(left) + formatRaw(right)
				continue
			}
			left = asFloat(left) + asFloat(right)
		} else {
			left = asFloat(left) - asFloat(right)
		}
	}
	return left, nil
}

func (p *exprParser) parseMul() (any, error) {
	left, err := p.parsePow()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokStar || p.peek().kind == tokSlash || p.peek().kind == tokPercent {
		op := p.next().kind
		right, err := p.parsePow()
		if err != nil {
			return nil, err
		}
		lf, rf := asFloat(left), asFloat(right)
		switch op {
		case tokStar:
			left = lf * rf
		case tokSlash:
			if rf == 0 {
				left = 0.0
			} else {
				left = lf / rf
			}
		case tokPercent:
			if rf == 0 {
				left = 0.0
			} else {
				left = math.Mod(lf, rf)
			}
		}
	}
	return left, nil
}

func (p *exprParser) parsePow() (any, error) {
	base, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tokCaret {
		p.next()
		exp, err := p.parsePow()
		if err != nil {
			return nil, err
		}
		v := math.Pow(asFloat(base), asFloat(exp))
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0.0, nil
		}
		return v, nil
	}
	return base, nil
}

func (p *exprParser) parseUnary() (any, error) {
	if err := p.step(); err != nil {
		return nil, err
	}
	switch p.peek().kind {
	case tokMinus:
		p.next()
		v, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return -asFloat(v), nil
	case tokPlus:
		p.next()
		v, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return asFloat(v), nil
	case tokBang:
		p.next()
		v, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return !asBool(v), nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (any, error) {
	tok := p.next()
	switch tok.kind {
	case tokNumber:
		return tok.num, nil
	case tokString:
		return tok.text, nil
	case tokLParen:
		val, err := p.parseTernary()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, errors.New("missing ')'")
		}
		p.next()
		return val, nil
	case tokIdent:
		if p.peek().kind == tokLParen {
			return p.parseCall(tok.text)
		}
		switch tok.text {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "pi", "PI":
			return math.Pi, nil
		}
		if p.env != nil {
			if v, ok := p.env[tok.text]; ok {
				return v, nil
			}
		}
		return 0.0, nil
	default:
		return nil, fmt.Errorf("unexpected token %q", tok.text)
	}
}

func (p *exprParser) parseCall(name string) (any, error) {
	p.next() // consume '('
	var args []any
	if p.peek().kind != tokRParen {
		for {
			v, err := p.parseTernary()
			if err != nil {
				return nil, err
			}
			args = append(args, v)
			if p.peek().kind != tokComma {
				break
			}
			p.next()
		}
	}
	if p.peek().kind != tokRParen {
		return nil, fmt.Errorf("missing ')' in call to %s", name)
	}
	p.next()
	return callBuiltin(strings.ToLower(name), args)
}

func callBuiltin(name string, args []any) (any, error) {
	switch name {
	case "min":
		if len(args) == 0 {
			return 0.0, nil
		}
		m := asFloat(args[0])
		for _, a := range args[1:] {
			if f := asFloat(a); f < m {
				m = f
			}
		}
		return m, nil
	case "max":
		if len(args) == 0 {
			return 0.0, nil
		}
		m := asFloat(args[0])
		for _, a := range args[1:] {
			if f := asFloat(a); f > m {
				m = f
			}
		}
		return m, nil
	case "sum":
		total := 0.0
		for _, a := range args {
			total += asFloat(a)
		}
		return total, nil
	case "avg":
		if len(args) == 0 {
			return 0.0, nil
		}
		total := 0.0
		for _, a := range args {
			total += asFloat(a)
		}
		return total / float64(len(args)), nil
	case "abs":
		if len(args) == 0 {
			return 0.0, nil
		}
		return math.Abs(asFloat(args[0])), nil
	case "round":
		if len(args) == 0 {
			return 0.0, nil
		}
		if len(args) >= 2 {
			p := math.Pow(10, asFloat(args[1]))
			return math.Round(asFloat(args[0])*p) / p, nil
		}
		return math.Round(asFloat(args[0])), nil
	case "floor":
		if len(args) == 0 {
			return 0.0, nil
		}
		return math.Floor(asFloat(args[0])), nil
	case "ceil":
		if len(args) == 0 {
			return 0.0, nil
		}
		return math.Ceil(asFloat(args[0])), nil
	case "sqrt":
		if len(args) == 0 || asFloat(args[0]) < 0 {
			return 0.0, nil
		}
		return math.Sqrt(asFloat(args[0])), nil
	case "pow":
		if len(args) < 2 {
			return 0.0, nil
		}
		v := math.Pow(asFloat(args[0]), asFloat(args[1]))
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0.0, nil
		}
		return v, nil
	case "clamp":
		if len(args) < 3 {
			return 0.0, nil
		}
		v, lo, hi := asFloat(args[0]), asFloat(args[1]), asFloat(args[2])
		if v < lo {
			return lo, nil
		}
		if v > hi {
			return hi, nil
		}
		return v, nil
	case "if":
		if len(args) < 2 {
			return 0.0, nil
		}
		if asBool(args[0]) {
			return args[1], nil
		}
		if len(args) >= 3 {
			return args[2], nil
		}
		return 0.0, nil
	case "len":
		if len(args) == 0 {
			return 0.0, nil
		}
		return float64(len([]rune(formatRaw(args[0])))), nil
	default:
		return nil, fmt.Errorf("unknown function %q", name)
	}
}

// Interpolate expands {{ expr }} and {{ expr | format }} placeholders inside s
// using env. Unmatched braces or failing expressions remain intact.
func Interpolate(s string, env map[string]any) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	var out strings.Builder
	rest := s
	for {
		open := strings.Index(rest, "{{")
		if open < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:open])
		after := rest[open+2:]
		closeIdx := strings.Index(after, "}}")
		if closeIdx < 0 {
			out.WriteString(rest[open:])
			break
		}
		inner := strings.TrimSpace(after[:closeIdx])
		exprPart, fmtPart := splitPipe(inner)
		val, err := Eval(exprPart, env)
		if err != nil {
			out.WriteString(rest[open : open+2+closeIdx+2])
		} else {
			out.WriteString(FormatValue(val, fmtPart))
		}
		rest = after[closeIdx+2:]
	}
	return out.String()
}

func splitPipe(s string) (expr, format string) {
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr != 0 {
			if ch == inStr {
				inStr = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inStr = ch
			continue
		}
		if ch == '|' && (i+1 >= len(s) || s[i+1] != '|') && (i == 0 || s[i-1] != '|') {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
		}
	}
	return s, ""
}

// FormatValue formats a value with an optional format spec:
// "", "int", "fixed:N", "number", "percent", "percent:N", "currency", "currency:¥".
func FormatValue(v any, format string) string {
	format = strings.TrimSpace(format)
	if format == "" {
		return formatRaw(v)
	}
	kind, arg, _ := strings.Cut(format, ":")
	f := asFloat(v)
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "int":
		return addCommas(fmt.Sprintf("%.0f", math.Round(f)))
	case "fixed":
		prec := 2
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 0 && n <= 6 {
			prec = n
		}
		return fmt.Sprintf("%.*f", prec, f)
	case "number":
		prec := -1
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 0 && n <= 6 {
			prec = n
		}
		if prec >= 0 {
			return addCommas(fmt.Sprintf("%.*f", prec, f))
		}
		return addCommas(formatFloatCompact(f))
	case "percent":
		prec := 1
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 0 && n <= 4 {
			prec = n
		}
		return fmt.Sprintf("%.*f%%", prec, f*100)
	case "currency":
		sym := strings.TrimSpace(arg)
		if sym == "" {
			sym = "¥"
		}
		neg := ""
		if f < 0 {
			neg = "-"
			f = -f
		}
		return neg + sym + addCommas(fmt.Sprintf("%.2f", f))
	default:
		return formatRaw(v)
	}
}

func formatRaw(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return formatFloatCompact(x)
	case int:
		return strconv.Itoa(x)
	default:
		return fmt.Sprint(x)
	}
}

func formatFloatCompact(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "0"
	}
	if math.Abs(f-math.Round(f)) < 1e-9 && math.Abs(f) < 1e15 {
		return fmt.Sprintf("%.0f", math.Round(f))
	}
	s := strconv.FormatFloat(f, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

func addCommas(s string) string {
	neg := ""
	if strings.HasPrefix(s, "-") {
		neg = "-"
		s = s[1:]
	}
	intPart, decPart, hasDec := strings.Cut(s, ".")
	if len(intPart) <= 3 {
		if hasDec {
			return neg + intPart + "." + decPart
		}
		return neg + intPart
	}
	var b strings.Builder
	rem := len(intPart) % 3
	if rem > 0 {
		b.WriteString(intPart[:rem])
	}
	for i := rem; i < len(intPart); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(intPart[i : i+3])
	}
	if hasDec {
		b.WriteByte('.')
		b.WriteString(decPart)
	}
	return neg + b.String()
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil {
			return f
		}
		return 0
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		return x != "" && x != "false" && x != "0"
	default:
		return false
	}
}

func equalValues(a, b any) bool {
	if sa, ok := a.(string); ok {
		if sb, ok := b.(string); ok {
			return sa == sb
		}
	}
	if ba, ok := a.(bool); ok {
		if bb, ok := b.(bool); ok {
			return ba == bb
		}
	}
	return math.Abs(asFloat(a)-asFloat(b)) < 1e-9
}
