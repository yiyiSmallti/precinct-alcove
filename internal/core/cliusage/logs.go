package cliusage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Counts struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Read      int64 `json:"cache_read_input_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Write     int64 `json:"cache_creation_input_tokens"`
	Creation  struct {
		Hour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (n Counts) Total() int64 { return n.Input + n.Output + n.Read + n.Write }

type Row struct {
	Name                                         string
	Tokens, Input, Output, Read, Write, Unpriced int64
	USD                                          float64
}
type Report struct {
	Total                      Row
	Models, Projects, Sessions []Row
	Skipped                    int
}

type record struct {
	model, project, session string
	n                       Counts
}

type scanner struct {
	prices Prices
	report Report
	groups [3]map[string]*Row
	seen   map[string]record
}

func (s *scanner) add(r record, sign int64) {
	n := r.n
	rates, priced := s.prices.Lookup(r.model, n.Input+n.Read+n.Write)
	hour := min(n.Write, n.Creation.Hour)
	usd := (rates.Input*float64(n.Input) + rates.Output*float64(n.Output) + rates.Read*float64(n.Read) + rates.Write*float64(n.Write-hour) + rates.Hour*float64(hour)) / 1e6
	merge := func(row *Row) {
		row.Input += sign * n.Input
		row.Output += sign * n.Output
		row.Read += sign * n.Read
		row.Write += sign * n.Write
		row.Tokens += sign * n.Total()
		if !priced {
			row.Unpriced += sign * n.Total()
		}
		row.USD += float64(sign) * usd
	}
	merge(&s.report.Total)
	for i, name := range []string{r.model, r.project, r.session} {
		if name == "" {
			name = "未知"
		}
		if s.groups[i][name] == nil {
			s.groups[i][name] = &Row{Name: name}
		}
		merge(s.groups[i][name])
	}
}

func Scan(claudeHome, codexHome string, prices Prices) Report {
	s := scanner{prices: prices, seen: map[string]record{}}
	for i := range s.groups {
		s.groups[i] = map[string]*Row{}
	}
	for _, src := range []struct {
		home, dir string
		claude    bool
	}{
		{claudeHome, "projects", true}, {codexHome, "sessions", false}, {codexHome, "archived_sessions", false},
	} {
		if src.home == "" {
			continue
		}
		_ = filepath.WalkDir(filepath.Join(src.home, src.dir), func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				if !os.IsNotExist(err) {
					s.report.Skipped++
				}
				return nil
			}
			if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl") {
				s.file(path, src.claude)
			}
			return nil
		})
	}
	for i, rows := range []*[]Row{&s.report.Models, &s.report.Projects, &s.report.Sessions} {
		for _, row := range s.groups[i] {
			if row.Tokens > 0 {
				*rows = append(*rows, *row)
			}
		}
		sort.Slice(*rows, func(i, j int) bool {
			a, b := (*rows)[i], (*rows)[j]
			if a.Tokens == b.Tokens {
				return a.Name < b.Name
			}
			return a.Tokens > b.Tokens
		})
	}
	return s.report
}

type logLine struct {
	Type, UUID, RequestID, SessionID, Cwd, Timestamp string
	Message                                          struct {
		ID, Model string
		Usage     Counts
	}
	Payload struct {
		Type, ID, Cwd, Model string
		Info                 struct {
			Total *Counts `json:"total_token_usage"`
			Last  *Counts `json:"last_token_usage"`
		}
	}
}

func (s *scanner) file(path string, claude bool) {
	f, err := os.Open(path)
	if err != nil {
		s.report.Skipped++
		return
	}
	defer f.Close()
	in := bufio.NewScanner(f)
	in.Buffer(nil, 32<<20)
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	var project, model string
	var prev *Counts
	for in.Scan() {
		var l logLine
		if json.Unmarshal(in.Bytes(), &l) != nil {
			s.report.Skipped++
			continue
		}
		var n Counts
		var key string
		if claude {
			if l.Cwd != "" {
				project = l.Cwd
			}
			if l.SessionID != "" {
				session = l.SessionID
			}
			if l.Type != "assistant" || l.Message.Model == "<synthetic>" {
				continue
			}
			model = l.Message.Model
			n = l.Message.Usage
			if l.Message.ID != "" {
				key = "msg/" + l.Message.ID + "/" + l.RequestID
			} else if l.UUID != "" {
				key = "uuid/" + l.UUID
			}
		} else {
			p := l.Payload
			switch l.Type {
			case "session_meta", "turn_context":
				if p.Cwd != "" {
					project = p.Cwd
				}
				if l.Type == "session_meta" && p.ID != "" {
					session = p.ID
				}
				if p.Model != "" {
					model = p.Model
				}
				continue
			case "event_msg":
				if p.Type != "token_count" {
					continue
				}
			default:
				continue
			}
			if p.Model != "" {
				model = p.Model
			}
			var next *Counts
			n, next = codexDelta(prev, p.Info.Total, p.Info.Last)
			prev = next
			n.Read = min(n.Input, max(n.Read, n.Cached))
			n.Input -= n.Read
			if l.Timestamp != "" {
				// Forks may copy the same usage event under a new session ID.
				key = fmt.Sprintf("codex/%s/%v/%v", l.Timestamp, p.Info.Total, p.Info.Last)
			}
		}
		if n.Total() <= 0 || n.Input < 0 || n.Output < 0 || n.Read < 0 || n.Write < 0 || n.Creation.Hour < 0 {
			continue
		}
		r := record{model, project, session, n}
		if key != "" {
			if old, ok := s.seen[key]; ok {
				// Streaming Claude chunks and copied transcripts can repeat a reply.
				if old.n.Total() >= n.Total() {
					continue
				}
				s.add(old, -1)
			}
			s.seen[key] = r
		}
		s.add(r, 1)
	}
	if in.Err() != nil {
		s.report.Skipped++
	}
}

// Codex includes cached input in input and reasoning in output. Prefer the
// billable last request when totals are rewritten by compaction or resume.
func codexDelta(prev, total, last *Counts) (Counts, *Counts) {
	if total == nil {
		if last == nil {
			return Counts{}, prev
		}
		if prev == nil {
			return *last, nil
		}
		next := *prev
		next.Input += last.Input
		next.Output += last.Output
		next.Cached = max(next.Read, next.Cached) + max(last.Read, last.Cached)
		next.Reasoning += last.Reasoning
		return *last, &next
	}
	if prev == nil {
		if last != nil {
			return *last, total
		}
		return *total, total
	}
	if *total == *prev {
		return Counts{}, prev
	}
	delta := Counts{Input: total.Input - prev.Input, Output: total.Output - prev.Output, Cached: max(total.Cached, total.Read) - max(prev.Cached, prev.Read), Reasoning: total.Reasoning - prev.Reasoning}
	if min(delta.Input, delta.Output, delta.Cached) < 0 {
		if last == nil {
			return Counts{}, total
		}
		// A small regression is a stale snapshot. A larger drop starts a new baseline.
		magnitude := func(c *Counts) int64 { return c.Input + c.Output + c.Reasoning + max(c.Cached, c.Read) }
		before, after, increment := magnitude(prev), magnitude(total), magnitude(last)
		if min(before, after, increment) > 0 && (after*100 >= 98*before || after+2*increment >= before) {
			return Counts{}, prev
		}
	}
	if last != nil {
		return *last, total
	}
	return delta, total
}
