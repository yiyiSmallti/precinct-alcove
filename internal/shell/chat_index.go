package shell

import (
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A slot belongs to one view (or one unopened transcript). Only the UI
// mutates it. Workers receive immutable indexes and publish completed hits.
type chatDocument struct {
	index       *chatIndex
	busy, dirty bool
	count       int
	tail        *events.Entry
	last        string
	updated     time.Time
	results     [2]chatAnswer // the palette can open over a filtered board
}

const chatRefresh = 120 * time.Millisecond

type chatAnswer struct{ query, snippet string }
type indexJob struct {
	slot  *chatDocument
	old   *chatIndex
	read  func() []chatLine
	delay bool
}

func (t *taskView) document() *chatDocument {
	es := displayEntries(t)
	if len(es) == 0 {
		t.chat.search = nil
		return nil
	}
	if t.chat.search == nil {
		t.chat.search = &chatDocument{}
	}
	d := t.chat.search
	tail := es[len(es)-1]
	if d.count != len(es) || d.tail != tail || d.last != tail.Text {
		d.count, d.tail, d.last, d.dirty = len(es), tail, tail.Text, true
	}
	return d
}

// Copy just the user/assistant fields under the lock, one task at a time.
// Parsing dispatch envelopes, normalizing messages and indexing text all
// happen after releasing it. Entries themselves mutate during streaming.
func (s *Shell) indexTaskLines(t *taskView) []chatLine {
	s.mu.Lock()
	snap := &taskView{session: events.NewSession(t.meta.ID)}
	snap.meta.Source = t.meta.Source
	for i, e := range displayEntries(t) {
		if i != 0 && e.Kind != events.User && e.Kind != events.Assistant {
			continue
		}
		copy := &events.Entry{Kind: e.Kind, Key: e.Key, Text: e.Text, WorkRound: e.WorkRound, From: e.From, Streaming: e.Streaming, Images: e.Images}
		snap.session.Entries = append(snap.session.Entries, copy)
	}
	s.mu.Unlock()
	return taskLines(snap)
}

func (d *chatDocument) lookup(q string, read func() []chatLine, batch *[]indexJob) string {
	if d == nil {
		return ""
	}
	if !d.dirty {
		for _, result := range d.results {
			if result.query == q {
				return result.snippet
			}
		}
	}
	if !d.busy {
		if d.index != nil && !d.dirty {
			read = nil
		}
		if d.dirty && (d.tail == nil || !d.tail.Streaming) {
			d.results = [2]chatAnswer{}
		}
		*batch = append(*batch, indexJob{d, d.index, read, d.dirty && time.Since(d.updated) < chatRefresh})
		d.busy, d.dirty = true, false
	}
	// Keep the previous hit visible while a streamed answer grows.
	if d.tail != nil && d.tail.Streaming {
		for _, result := range d.results {
			if result.query == q {
				return result.snippet
			}
		}
	}
	return ""
}

func (s *Shell) indexBatch(q string, jobs []indexJob) {
	// Collapse a burst of stream events into one refresh. Process other
	// conversations first, so an active task never delays cold results.
	// Publish in batches rather than forcing one frame per conversation.
	type completion struct {
		slot   *chatDocument
		index  *chatIndex
		answer chatAnswer
	}
	for _, delay := range []bool{false, true} {
		wait := delay
		var ready []completion
		last := time.Now()
		publish := func() {
			if len(ready) == 0 {
				return
			}
			results := ready
			ready = nil
			last = time.Now()
			s.post(func() {
				for _, result := range results {
					d := result.slot
					if d.index != result.index {
						d.results = [2]chatAnswer{}
						d.updated = time.Now()
					}
					d.index, d.busy = result.index, false
					d.results = [2]chatAnswer{result.answer, d.results[0]}
				}
			})
		}
		for _, job := range jobs {
			if job.delay != delay {
				continue
			}
			if s.quitting.Load() {
				return
			}
			if wait {
				time.Sleep(chatRefresh)
				wait = false
			}
			index := job.old
			if job.read != nil {
				index = indexLines(job.read(), job.old)
			}
			ready = append(ready, completion{job.slot, index, chatAnswer{q, index.match(q)}})
			if time.Since(last) >= 16*time.Millisecond {
				publish()
			}
		}
		publish()
	}
}

// Fold and hash only new/changed lines. Old bits may yield extra candidates,
// never false matches, since match checks the actual text.
func indexLines(lines []chatLine, old *chatIndex) *chatIndex {
	d := &chatIndex{lines: lines, folded: make([]string, len(lines))}
	if old != nil {
		d.grams = old.grams
	}
	for i, line := range lines {
		if old != nil && i < len(old.lines) && line.text == old.lines[i].text {
			d.folded[i] = old.folded[i]
			continue
		}
		f := strings.ToLower(line.text)
		d.folded[i] = f
		var prev rune
		for j, r := range f {
			if j != 0 {
				slot, bit := gram(prev, r)
				d.grams[slot] |= bit
			}
			prev = r
		}
	}
	return d
}
