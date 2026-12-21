package shell

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// threadRow is one row of a conversation: a message of the user's, a
// turn's trace, or a card after them. A row always draws something: the
// list spaces its rows evenly, and an empty one would leave a double gap.
type threadRow struct {
	key  string
	draw func()
	run  []*events.Entry // the turn it traces, if it does
}

// threadList is a conversation's list: only the rows in view are built, so
// a frame costs the same however long the conversation is. It follows its
// end while it shows it, and keeps its place by the row at its top
// otherwise.
type threadList struct {
	list ui.ListState
	// foot is the room under the last row that keeps the line the user
	// pressed under the pointer: a fold closing at the end of a
	// conversation leaves less under it than the page shows, which would
	// pull the whole page down. laid is the foot the last frame laid out.
	foot, laid float32
	// folds is what was open in the last frame, to tell a fold pressed;
	// until is when it is done moving, and nudge what the place was moved
	// by to stop following the end.
	folds     [2]int
	seenFolds bool
	until     time.Time
	nudge     float32
	lastY     float32
	// revealed is the subagent last scrolled to (taskView.agentReveal).
	revealed string
}

// rest is how far the conversation scrolls by what it holds, its foot
// aside: 0 or less when it fits the page.
func (th *threadList) rest(track *ui.ScrollState) float32 { return track.MaxY - th.laid }

// away reports whether the reader is further up than the conversation's end.
func (th *threadList) away(track *ui.ScrollState) bool {
	r := th.rest(track)
	return r > 0 && track.Y < r-1
}

// toEnd takes the conversation to its end, where it follows it again.
func (th *threadList) toEnd(track *ui.ScrollState) {
	th.foot, th.until = 0, time.Time{}
	track.Y = math.MaxFloat32
}

// foldsOpen counts the folds the user set, and those of them open: either
// changes as one is pressed.
func foldsOpen(open map[string]bool) [2]int {
	n := [2]int{len(open), 0}
	for _, on := range open {
		if on {
			n[1]++
		}
	}
	return n
}

// foldStill is how long after a fold is pressed its line is held: while the
// fold moves (foldTime), and the frames that settle it.
const foldStill = foldTime + 100*time.Millisecond

// place says how the list stands in this frame: following its end, or
// holding still while a fold pressed in it moves.
func (th *threadList) place(c *ui.Context, track *ui.ScrollState, folds [2]int) {
	now := c.Now()
	if th.seenFolds && folds != th.folds {
		if track.Y <= track.MaxY {
			// A list following its end lets go of it only as it is
			// scrolled: a hair up now, and back in the next pass.
			if th.nudge == 0 {
				th.nudge = 0.6
				track.Y -= th.nudge
			}
			th.until = now.Add(foldStill)
		}
	} else if th.nudge != 0 {
		track.Y += th.nudge
		th.nudge = 0
	}
	th.folds, th.seenFolds = folds, true
	if now.Before(th.until) {
		_, h := c.Size()
		th.foot = h
		c.After(th.until.Sub(now))
	} else if th.foot > 0 {
		// Only what the place still needs: scrolling up, or more of the
		// conversation coming, takes the rest of it.
		need := track.Y - th.rest(track)
		switch {
		case track.Y > track.MaxY:
			need = 0
		case need <= 0 && track.Y == th.lastY:
			// What came in filled it: the reader was at the end.
			track.Y, need = math.MaxFloat32, 0
		}
		th.foot = max(0, min(th.foot, need))
	}
	th.lastY = track.Y
	th.list.FollowEnd = th.foot == 0
}

// thread draws a conversation's rows in th at the reading width, top and
// foot DIPs of room at its ends, its place kept in track. folds is what is
// open in it (foldsOpen).
func (s *Shell) thread(c *ui.Context, pal *palette, th *threadList, track *ui.ScrollState, key string, top, foot float32, folds [2]int, rows []threadRow) {
	fadingScroll(c, pal, track, func() ui.Element {
		// The foot as the last frame laid it out, which MaxY counts.
		if r := ui.Box(c).Key("thread-foot").Absolute().Size(1, th.foot).LayoutBounds(); r.W > 0 {
			th.laid = r.H
		} else if !th.away(track) && th.foot == 0 {
			// Shown again: what came while another page showed is at the end
			// the reader was at.
			track.Y = math.MaxFloat32
		}
		th.place(c, track, folds)
		sc := ui.List(c.Key("thread:"+key), &th.list, len(rows)).Grow(1).Padding(top, s.chatGutter(c), foot+th.foot).Gap(16).TrackScroll(track)
		sc.ItemKey(func(i int) any { return rows[i].key })
		sc.Rows(func(r ui.ListRow) {
			if !s.viewing {
				// The list builds a row it turns out to lack as it is laid
				// out, after the view gave the state back.
				s.mu.Lock()
				defer s.mu.Unlock()
			}
			ui.Column(c).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Gap(16).Children(rows[r.Index].draw)
			})
		})
		return sc
	})
}

// reveal scrolls to the row holding entry key, once: a row out of view is
// not built, so it cannot ask for that itself.
func (th *threadList) reveal(key string, rows []threadRow) {
	if key == th.revealed {
		return
	}
	th.revealed = key
	for i := range rows {
		if key != "" && slices.ContainsFunc(rows[i].run, func(e *events.Entry) bool { return e.Key == key }) {
			th.list.ScrollIntoView(i)
			return
		}
	}
}

// find scrolls to the row holding what the reader looks for. A row in view
// takes it from there, down to the match itself, and ends the request.
func (th *threadList) find(r *chatReader, rows []threadRow) {
	if !r.reveal || r.target == "" {
		return
	}
	for i := range rows {
		if rows[i].key == "user:"+r.target || slices.ContainsFunc(rows[i].run, func(e *events.Entry) bool { return e.Key == r.target }) {
			if first, last := th.list.Visible(); i < first || i > last {
				th.list.ScrollIntoView(i)
			}
			return
		}
	}
}

// changesSeen is what changesIn reads of an entry.
type changesSeen struct {
	e          *events.Entry
	name, args string
	isError    bool
}

// changesCache is a task's changes, worked out again only when one of its
// steps changed: reading them means parsing every call of the conversation.
type changesCache struct {
	seen []changesSeen
	out  changes
}

// changes is what the task's steps did to its files.
func (tk *taskView) changes() changes { return tk.changesOf(tk.session.Entries) }

func (tk *taskView) changesOf(entries []*events.Entry) changes {
	cc := &tk.changed
	n, same := 0, cc.out.steps != nil
	for _, e := range entries {
		if e.Kind != events.Tool {
			continue
		}
		x := changesSeen{e, e.ToolName, e.Args, e.IsError}
		switch {
		case n == len(cc.seen):
			cc.seen, same = append(cc.seen, x), false
		case cc.seen[n] != x:
			cc.seen[n], same = x, false
		}
		n++
	}
	if same && n == len(cc.seen) {
		return cc.out
	}
	cc.seen = slices.Clip(cc.seen[:n])
	cc.out = changesIn(entries)
	return cc.out
}

// blockState is the state a figure or a form in a reply keeps from frame to
// frame. The entry being drawn (mdEntry) keys it, for a row scrolled out of
// view is not built, and takes the state of its elements with it.
func blockState[T any](s *Shell, box ui.Element, name string, index int, init func() T) *T {
	if s.mdEntry == "" {
		return ui.Local(box, name, init)
	}
	k := fmt.Sprintf("%s\x00%s:%d", s.mdEntry, name, index)
	if v, ok := s.mdBlocks[k].(*T); ok {
		return v
	}
	if s.mdBlocks == nil {
		s.mdBlocks = map[string]any{}
	}
	v := new(T)
	*v = init()
	s.mdBlocks[k] = v
	return v
}

// inEntry draws fn as the reply of entry key, whose blocks keep their state
// by it (blockState).
func (s *Shell) inEntry(tk *taskView, key string, fn func()) {
	was := s.mdEntry
	s.mdEntry = tk.meta.ID + "\x00" + key
	fn()
	s.mdEntry = was
}
