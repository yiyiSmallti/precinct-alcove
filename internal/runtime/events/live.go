package events

import (
	"maps"
	"slices"
)

// LiveState is what a Snapshot leaves out of a conversation still going on:
// the entries being streamed, with what is needed to go on streaming into
// them, and the output of the commands that run. It is sent to another
// device that joins in the middle of a turn, and never saved.
type LiveState struct {
	Entries []LiveEntry `json:"entries,omitempty"`
	// Outputs is what the running calls printed so far, by call id.
	Outputs  map[string]string `json:"outputs,omitempty"`
	Attempts map[string]string `json:"attempts,omitempty"`
	// Settled is the turns/steps whose final message came last: a chunk of
	// theirs still on its way is late.
	Settled []string `json:"settled,omitempty"`
}

// LiveEntry is an entry still streaming: At is its place among all the
// entries, Stream and Key where its next chunks find it.
type LiveEntry struct {
	At     int    `json:"at"`
	Stream string `json:"stream,omitempty"` // text, reasoning, call or compaction
	Key    string `json:"key,omitempty"`
	Call   int    `json:"call,omitempty"` // compaction: the summary call it comes from
	Entry  Entry  `json:"entry"`
}

// maxSettled bounds LiveState.Settled: only the latest steps can have
// chunks on their way.
const maxSettled = 8

// LiveSnapshot is Snapshot with what is still being streamed.
func (s *Session) LiveSnapshot() Snapshot {
	out := s.Snapshot()
	live := &LiveState{Attempts: maps.Clone(s.attempts)}
	type place struct{ stream, key string }
	places := map[*Entry]place{}
	for stream, m := range map[string]map[string]*Entry{"text": s.live, "reasoning": s.think, "call": s.calls, "compaction": s.compactions} {
		for key, en := range m {
			places[en] = place{stream, key}
		}
	}
	for i, en := range s.Entries {
		if en.Kind == Tool && !en.Done && en.CallID != "" && en.Output != "" {
			if live.Outputs == nil {
				live.Outputs = map[string]string{}
			}
			live.Outputs[en.CallID] = en.Output
		}
		if !en.Streaming {
			continue
		}
		p := places[en]
		live.Entries = append(live.Entries, LiveEntry{At: i, Stream: p.stream, Key: p.key, Call: s.compactCall[p.key], Entry: en.SnapshotEntry()})
	}
	live.Settled = slices.Collect(maps.Keys(s.settled))
	slices.SortFunc(live.Settled, func(a, b string) int {
		if len(a) != len(b) { // "turn/step/": longer numbers are later ones
			return len(a) - len(b)
		}
		if a < b {
			return -1
		}
		return 1
	})
	if n := len(live.Settled) - maxSettled; n > 0 {
		live.Settled = live.Settled[n:]
	}
	out.Live = live
	return out
}

// AllEntries is the snapshot's conversation as it shows: the entries still
// streaming at their place, and what running commands printed.
func (snap Snapshot) AllEntries() []Entry {
	all := make([]Entry, 0, len(snap.Entries))
	snap.eachEntry(func(e Entry, _ *LiveEntry) { all = append(all, e) })
	return all
}

func (snap Snapshot) eachEntry(f func(Entry, *LiveEntry)) {
	var live []LiveEntry
	outputs := map[string]string{}
	if snap.Live != nil {
		live, outputs = snap.Live.Entries, snap.Live.Outputs
	}
	n := 0
	emit := func(e Entry, l *LiveEntry) {
		if e.CallID != "" && !e.Done {
			e.Output = outputs[e.CallID]
		}
		e.Streaming = l != nil
		f(e, l)
		n++
	}
	for _, e := range snap.Entries {
		for len(live) > 0 && live[0].At <= n {
			emit(live[0].Entry, &live[0])
			live = live[1:]
		}
		emit(e, nil)
	}
	for i := range live {
		emit(live[i].Entry, &live[i])
	}
}

// restoreStream lets the next chunks go on with en, restored from l.
func (s *Session) restoreStream(en *Entry, l *LiveEntry) {
	if l.Key == "" {
		return
	}
	switch l.Stream {
	case "text":
		s.live[l.Key] = en
	case "reasoning":
		s.think[l.Key] = en
	case "call":
		s.calls[l.Key] = en
	case "compaction":
		s.compactions[l.Key] = en
		s.compactCall[l.Key] = l.Call
	}
}
