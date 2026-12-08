package sessexport

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	pubredact "github.com/yiyiSmallti/precinct-gatehouse/redact"
	"github.com/yiyiSmallti/precinct-gatehouse/redact/rules"
)

// Version names the masking a page went through: the known-secret pass,
// Gatehouse's rule pack and the tool-result cut.
const Version = "alcove-sessions/1+" + pubredact.RulesVersion

// Tool results over maxResult keep only keepEdge bytes of their head and of
// their tail (ADR 0013 §2).
const (
	maxResult = 64 << 10
	keepEdge  = 8 << 10
)

// minSecret is the shortest value masked as a known secret: shorter ones
// would mask ordinary words.
const minSecret = 8

// Secret is a value Alcove knows to be secret (a stored key, a token it
// injected into a runtime), replaced verbatim by «secret:Name».
type Secret struct {
	Name, Value string
}

// Policy is the organization's masking choice for one read.
type Policy struct {
	// Key is the organization's session masking key: the same value masks
	// to the same placeholder across the organization.
	Key []byte
	// Kinds maps a rule kind (PHONE, EMAIL, …) to "mask" or "keep"; a kind
	// not listed is masked. SECRET is always masked.
	Kinds            map[string]string
	IncludeReasoning bool
}

// Redactor masks events before they leave Alcove.
type Redactor struct {
	Secrets []Secret
	Policy  Policy
	det     *rules.Detector
	Hits    map[string]int
}

// NewRedactor checks the policy and sorts the secrets longest first, so a
// secret that contains another is replaced whole.
func NewRedactor(secrets []Secret, p Policy) (*Redactor, error) {
	if len(p.Key) < 16 {
		return nil, errors.New("redaction.key must be at least 16 bytes (base64)")
	}
	var ss []Secret
	for _, s := range secrets {
		if len(s.Value) >= minSecret {
			ss = append(ss, s)
		}
	}
	sort.SliceStable(ss, func(i, j int) bool { return len(ss[i].Value) > len(ss[j].Value) })
	return &Redactor{Secrets: ss, Policy: p, det: rules.New(nil), Hits: map[string]int{}}, nil
}

// Event masks one raw ledger event and returns it ready to hand out.
func (r *Redactor) Event(raw json.RawMessage) (map[string]any, error) {
	var ev map[string]any
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, err
	}
	if !r.Policy.IncludeReasoning {
		if ev["type"] == "reasoning" {
			return map[string]any{"seq": ev["seq"], "type": "reasoning", "at": ev["at"], "omitted": true}, nil
		}
		if inner, ok := ev["entry"].(map[string]any); ok && inner["type"] == "reasoning" {
			ev["entry"] = map[string]any{"type": "reasoning", "omitted": true}
		}
	}
	cut(ev)
	if inner, ok := ev["entry"].(map[string]any); ok {
		cut(inner)
	}
	out, _ := r.walk(ev).(map[string]any)
	return out, nil
}

// cut shortens an oversized tool result to its head and tail.
func cut(ev map[string]any) {
	for _, k := range []string{"result", "answer"} {
		s, ok := ev[k].(string)
		if !ok || len(s) <= maxResult {
			continue
		}
		head, tail := s[:keepEdge], s[len(s)-keepEdge:]
		for len(head) > 0 && !utf8.ValidString(head) {
			head = head[:len(head)-1]
		}
		for len(tail) > 0 && !utf8.ValidString(tail) {
			tail = tail[1:]
		}
		ev[k] = head + "\n…（中间省略 " + itoa(len(s)-len(head)-len(tail)) + " 字节）…\n" + tail
		ev["truncated"] = true
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (r *Redactor) walk(v any) any {
	switch x := v.(type) {
	case string:
		return r.Text(x)
	case map[string]any:
		for k, e := range x {
			if k == "seq" || k == "at" || k == "type" || k == "ref" {
				continue
			}
			x[k] = r.walk(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = r.walk(e)
		}
		return x
	}
	return v
}

// Text masks one string: known secrets first, then the rule pack.
func (r *Redactor) Text(s string) string {
	// Known secrets first, then the rules over the text between them: a
	// marker is never scanned again (its name could look like a key).
	// Markers the ledger already holds (masked when written) are kept as
	// they are when they name a secret Alcove knows; anything else that
	// only looks like one goes through the rules like other text.
	var b strings.Builder
	for len(s) > 0 {
		at, which := -1, -1
		for i, sec := range r.Secrets { // longest first: the first found at a position wins
			if j := strings.Index(s, sec.Value); j >= 0 && (at < 0 || j < at) {
				at, which = j, i
			}
		}
		if j, n := r.marker(s); n > 0 && (at < 0 || j < at) {
			r.rules(&b, s[:j])
			b.WriteString(s[j : j+n])
			r.Hits["KNOWN_SECRET"]++
			s = s[j+n:]
			continue
		}
		if at < 0 {
			r.rules(&b, s)
			break
		}
		r.rules(&b, s[:at])
		b.WriteString("«secret:" + r.Secrets[which].Name + "»")
		r.Hits["KNOWN_SECRET"]++
		s = s[at+len(r.Secrets[which].Value):]
	}
	return b.String()
}

// marker finds the first «secret:Name» in s whose Name is a known secret's,
// returning where and how long; n is 0 when there is none.
func (r *Redactor) marker(s string) (at, n int) {
	for off := 0; ; {
		j := strings.Index(s[off:], "«secret:")
		if j < 0 {
			return 0, 0
		}
		j += off
		end := strings.Index(s[j:], "»")
		if end < 0 {
			return 0, 0
		}
		name := s[j+len("«secret:") : j+end]
		for _, sec := range r.Secrets {
			if sec.Name == name {
				return j, end + len("»")
			}
		}
		off = j + len("«secret:")
	}
}

// rules masks what the Gatehouse rules find in s.
func (r *Redactor) rules(b *strings.Builder, s string) {
	last := 0
	for _, f := range r.det.Detect(s) {
		if f.Kind != rules.Secret && r.Policy.Kinds[f.Kind] == "keep" {
			continue
		}
		b.WriteString(s[last:f.Start])
		b.WriteString(pubredact.Placeholder(r.Policy.Key, f.Kind, s[f.Start:f.End]))
		last = f.End
		r.Hits[f.Kind]++
	}
	b.WriteString(s[last:])
}
