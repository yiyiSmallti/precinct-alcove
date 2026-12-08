// Package progstatus reads the Program Status Protocol (OSC 7501) from what
// a program writes to its terminal (ADR 0017 决定 5): a program reports
// what it is doing (idle, working, waiting on the user, done, failed) with
//
//	ESC ] 7501 ; state=working:app=claude-code ST
//
// and asks whether the terminal speaks it with ESC ] 7501 ; ? ST, which the
// terminal answers. Specification: superlogical.com/rex/docs/build/program-status.
package progstatus

import (
	"bytes"
	"encoding/base64"
	"strings"
)

// States are the states a report may carry.
const (
	Idle    = "idle"
	Working = "working"
	Blocked = "blocked"
	Done    = "done"
	Error   = "error"
	// Clear withdraws what the program reported before.
	Clear = "clear"
)

// QueryReply is the body of the answer to a support query: the states and
// kinds this terminal takes.
const QueryReply = "?:states=idle,working,done,blocked,error:kinds=permission,question,auth"

// Report is one status report.
type Report struct {
	State string
	// Kind is what a blocked program waits for (permission, question,
	// auth), App the program's name, Message what it says (decoded).
	Kind, App, Message string
	// Pairs are all the report's pairs, as sent.
	Pairs map[string]string
}

// maxBody caps a sequence's body: what runs longer is not a report.
const maxBody = 4096

var intro = []byte("\x1b]7501;")

// Scanner finds OSC 7501 sequences in output that arrives in pieces; the
// zero value is ready. It does not change the output.
type Scanner struct {
	// partial holds a sequence cut by the end of a piece, from its intro.
	partial []byte
}

// Event is what Scan found: a report, or a query to answer with Answer.
type Event struct {
	Report *Report
	// Query is set for ESC ] 7501 ; ? ST; Answer is the reply, ended as the
	// query was.
	Query  bool
	Answer []byte
}

// Scan returns the OSC 7501 sequences that end in p.
func (s *Scanner) Scan(p []byte) []Event {
	data := p
	if len(s.partial) > 0 {
		data = append(s.partial, p...)
		s.partial = nil
	}
	var out []Event
	for {
		i := bytes.Index(data, intro)
		if i < 0 {
			// The end may hold the start of an intro.
			for k := min(len(intro)-1, len(data)); k > 0; k-- {
				if bytes.HasPrefix(intro, data[len(data)-k:]) {
					s.partial = append([]byte(nil), data[len(data)-k:]...)
					break
				}
			}
			return out
		}
		body := data[i+len(intro):]
		end, term := terminator(body)
		if end == broken {
			// Another sequence began before this one ended: it is not one.
			data = body
			continue
		}
		if end < 0 {
			if len(body) <= maxBody {
				s.partial = append([]byte(nil), data[i:]...)
			}
			return out
		}
		if ev, ok := parse(string(body[:end]), term); ok {
			out = append(out, ev)
		}
		data = body[end+len(term):]
	}
}

// broken is terminator's answer for a body another sequence cut.
const broken = -2

// terminator finds where a body ends: BEL or ESC \; -1 when b ends first,
// broken when another escape sequence begins first.
func terminator(b []byte) (int, []byte) {
	for i, c := range b {
		switch {
		case c == 0x07:
			return i, b[i : i+1]
		case c == 0x1b && i+1 == len(b):
			return -1, nil
		case c == 0x1b && b[i+1] == '\\':
			return i, b[i : i+2]
		case c == 0x1b:
			return broken, nil
		}
	}
	return -1, nil
}

func parse(body string, term []byte) (Event, bool) {
	body = strings.TrimSpace(body)
	if body == "?" {
		return Event{Query: true, Answer: append([]byte("\x1b]7501;"+QueryReply), term...)}, true
	}
	pairs := map[string]string{}
	for _, pair := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(pair, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || !validKey(k) || !validValue(v) {
			continue // a malformed pair is ignored, the rest stands
		}
		pairs[k] = v
	}
	state := pairs["state"]
	switch state {
	case Idle, Working, Blocked, Done, Error, Clear:
	default:
		return Event{}, false
	}
	r := &Report{State: state, Kind: pairs["kind"], App: pairs["app"], Pairs: pairs}
	if m := pairs["msg"]; m != "" {
		if b, err := base64.StdEncoding.DecodeString(m); err == nil {
			r.Message = string(b)
		} else if b, err := base64.RawStdEncoding.DecodeString(m); err == nil {
			r.Message = string(b)
		}
	}
	return Event{Report: r}, true
}

func validKey(k string) bool {
	for _, c := range k {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

func validValue(v string) bool {
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("_.,+/=-", c)) {
			return false
		}
	}
	return true
}
