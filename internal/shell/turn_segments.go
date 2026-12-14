package shell

import "github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"

// turnSegment is one stretch of a turn in the order it happened: the words
// the model said, and the work that came after them and before it spoke
// again. A turn that opens with work has a first segment with no words; a
// turn still at work ends with one.
type turnSegment struct {
	// Texts are the model's replies that open this stretch, in order. Two
	// replies with no work between them say the same thing at once, so they
	// stay in one segment.
	Texts []*events.Entry
	// Items are the notices and the work under those words, in order. A run
	// of work with no notice in between is one step group.
	Items []*events.Entry
}

// Steps is the segment's work: every entry that is neither the model's words
// nor a notice (tool calls, reasoning, compactions, mode switches).
func (s turnSegment) Steps() []*events.Entry {
	out := make([]*events.Entry, 0, len(s.Items))
	for _, e := range s.Items {
		if e.Kind != events.Notice {
			out = append(out, e)
		}
	}
	return out
}

// turnSegments cuts one turn's entries in the order they happened: a reply
// opens a segment, and the tool calls and notices after it belong to that
// segment until the model speaks again. Work that comes before any words
// starts a segment of its own. The user's own message is drawn above the
// turn and is left out.
func turnSegments(run []*events.Entry) []turnSegment {
	segs := make([]turnSegment, 0, 4)
	for _, e := range run {
		switch e.Kind {
		case events.User:
			// The turn's message is not part of its trace.
		case events.Assistant:
			if n := len(segs); n > 0 && len(segs[n-1].Items) == 0 {
				segs[n-1].Texts = append(segs[n-1].Texts, e)
				continue
			}
			segs = append(segs, turnSegment{Texts: []*events.Entry{e}})
		default:
			if len(segs) == 0 {
				segs = append(segs, turnSegment{})
			}
			segs[len(segs)-1].Items = append(segs[len(segs)-1].Items, e)
		}
	}
	return segs
}

// turnBlock is one place on a turn's timeline: the model's words and the
// work right under them, or a notice standing between two stretches of work.
type turnBlock struct {
	Texts  []*events.Entry // the words that open this block (may be none)
	Steps  []*events.Entry // the work under those words, up to the next notice (may be none)
	Agents []*events.Entry // all linked subagents of the turn, once, at the end of its work
	Notice *events.Entry   // a notice on its own (nil otherwise)
}

// turnBlocks lays a turn's segments out block by block: words with the work
// right under them; a notice splits the work around it, so each stretch of
// steps between notices is a block of its own.
func turnBlocks(segs []turnSegment) []turnBlock {
	out := make([]turnBlock, 0, len(segs))
	var agents []*events.Entry
	lastWork := -1
	for _, s := range segs {
		open := -1 // the block at the end still collecting work
		if len(s.Texts) > 0 {
			out = append(out, turnBlock{Texts: s.Texts})
			open = len(out) - 1
		}
		for _, e := range s.Items {
			if e.Kind == events.Notice || e.Kind == events.ModeSwitch {
				out = append(out, turnBlock{Notice: e})
				open = -1
				continue
			}
			if open < 0 {
				out = append(out, turnBlock{})
				open = len(out) - 1
			}
			lastWork = open
			if e.Agent != "" {
				agents = append(agents, e)
			} else {
				out[open].Steps = append(out[open].Steps, e)
			}
		}
	}
	// Delegations can outlive the calls around them. Keep them together
	// above the final reply, outside ordinary step folds and their live limit.
	if len(agents) > 0 {
		out[lastWork].Agents = agents
	}
	return out
}
