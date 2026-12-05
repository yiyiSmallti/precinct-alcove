package events

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func liveCompaction(session, id string, call int, text string) (string, json.RawMessage) {
	b, _ := json.Marshal(map[string]any{"sessionId": session, "kind": "compaction", "compactionId": id, "call": call, "text": text})
	return "session.live", b
}

// TestProp_CompactionLateAndRetriedDeltas: compaction summary deltas come on
// another connection than the session events, so they arrive interleaved with
// them in any order: before compaction/start, after its summary or end, and
// with a later compaction's deltas behind an earlier one's end. Whatever the
// interleaving, each compaction id is one entry; while open it shows the text
// of its latest summary call (a retried call starts over); once its summary
// or end came, its text is the summary and later deltas change nothing.
// Covers bf94b49 (late deltas were appended again or opened an extra
// compaction; a retried call appended to the failed one).
func TestProp_CompactionLateAndRetriedDeltas(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		type msg struct {
			method string
			params json.RawMessage
			id     string
			call   int
			text   string
			closes bool
		}
		var durable, live []msg
		k := rapid.IntRange(1, 3).Draw(t, "compactions")
		summaries := map[string]string{}
		seq := 0
		for i := 1; i <= k; i++ {
			id := fmt.Sprintf("k%d", i)
			summaries[id] = fmt.Sprintf("summary of %s", id)
			calls := rapid.IntRange(1, 2).Draw(t, "calls")
			for c := 1; c <= calls; c++ {
				for j, n := 0, rapid.IntRange(1, 3).Draw(t, "deltas"); j < n; j++ {
					text := fmt.Sprintf("<%s c%d d%d>", id, c, j)
					m, p := liveCompaction("x", id, c, text)
					live = append(live, msg{method: m, params: p, id: id, call: c, text: text})
				}
			}
			m, p := ev("x", "compaction/start", float64(seq), fmt.Sprintf(`{"compactionId":%q,"turn":1}`, id))
			durable = append(durable, msg{method: m, params: p, id: id})
			m, p = ev("x", "compaction/summary", float64(seq+1), fmt.Sprintf(`{"compactionId":%q,"summary":[{"type":"text","text":%q}]}`, id, summaries[id]))
			durable = append(durable, msg{method: m, params: p, id: id, closes: true})
			m, p = ev("x", "compaction/end", float64(seq+2), fmt.Sprintf(`{"compactionId":%q,"turn":1}`, id))
			durable = append(durable, msg{method: m, params: p, id: id, closes: true})
			seq += 3
		}

		s := NewSession("x")
		var order []string // compaction ids in the order their entry appeared
		modelText := map[string]string{}
		lastCall := map[string]int{}
		closed := map[string]bool{}
		for len(durable)+len(live) > 0 {
			var m msg
			if len(live) == 0 || len(durable) > 0 && rapid.Bool().Draw(t, "durableNext") {
				m, durable = durable[0], durable[1:]
			} else {
				m, live = live[0], live[1:]
			}
			s.Apply(m.method, m.params)
			if !strings.Contains(strings.Join(order, ","), m.id) {
				order = append(order, m.id)
			}
			switch {
			case m.closes:
				closed[m.id], modelText[m.id] = true, summaries[m.id]
			case m.method == "session.live" && !closed[m.id]:
				if c, ok := lastCall[m.id]; ok && c != m.call {
					modelText[m.id] = ""
				}
				lastCall[m.id] = m.call
				modelText[m.id] += m.text
			}
			var got []*Entry
			for _, e := range s.Entries {
				if e.Kind == Compaction {
					got = append(got, e)
				}
			}
			if len(got) != len(order) {
				t.Fatalf("after %s %s: %d compaction entries for ids %v", m.method, m.params, len(got), order)
			}
			for i, id := range order {
				if got[i].Text != modelText[id] {
					t.Fatalf("after %s %s: compaction %s shows %q, want %q", m.method, m.params, id, got[i].Text, modelText[id])
				}
			}
		}
		for _, e := range s.Entries {
			if e.Kind == Compaction && e.Streaming {
				t.Fatalf("compaction still streaming after its end: %+v", e)
			}
		}
	})
}

// TestProp_FinalMessageBlockOrder: when a step's final assistant/message
// comes, the step's entries follow the message's block order (reasoning,
// text, tool calls), whichever of its blocks were streamed before (chunks
// can be missed, e.g. after a reconnect) and in how many pieces. Entries of
// earlier steps keep their place. Covers 20dfb72 (blocks that were not
// streamed were appended after the streamed ones, so a tool call could land
// above the text written before it).
func TestProp_FinalMessageBlockOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := NewSession("x")
		s.Apply(ev("x", "assistant/message", 1, `{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"text","text":"earlier"}]}}`))
		type blk struct{ typ, text, id string }
		var blocks []blk
		for i, n := 0, rapid.IntRange(0, 2).Draw(t, "reasoning"); i < n; i++ {
			blocks = append(blocks, blk{typ: "reasoning", text: fmt.Sprintf("think %d", i)})
		}
		for i, n := 0, rapid.IntRange(0, 2).Draw(t, "texts"); i < n; i++ {
			blocks = append(blocks, blk{typ: "text", text: fmt.Sprintf("say %d", i)})
		}
		for i, n := 0, rapid.IntRange(0, 3).Draw(t, "calls"); i < n; i++ {
			blocks = append(blocks, blk{typ: "tool-call", text: fmt.Sprintf(`{"n":%d}`, i), id: fmt.Sprintf("c%d", i)})
		}
		seq := 1.0
		for idx, b := range blocks {
			if !rapid.Bool().Draw(t, "streamed") {
				continue
			}
			cut := rapid.IntRange(0, len(b.text)).Draw(t, "cut")
			for _, piece := range []string{b.text[:cut], b.text[cut:]} {
				seq += 0.01
				var c map[string]any
				switch b.typ {
				case "reasoning":
					c = map[string]any{"type": "reasoning-delta", "index": idx, "text": piece}
				case "text":
					c = map[string]any{"type": "text-delta", "index": idx, "text": piece}
				default:
					c = map[string]any{"type": "tool-call-delta", "index": idx, "id": b.id, "name": "bash", "argumentsDelta": piece}
				}
				data, _ := json.Marshal(map[string]any{"turn": 1, "step": 2, "chunk": c})
				s.Apply(ev("x", "assistant/live-chunk", seq, string(data)))
			}
		}
		var content []map[string]string
		want := []string{"assistant:earlier"}
		for _, b := range blocks {
			switch b.typ {
			case "tool-call":
				content = append(content, map[string]string{"type": "tool-call", "id": b.id, "name": "bash", "arguments": b.text})
				want = append(want, "tool:"+b.text)
			default:
				content = append(content, map[string]string{"type": b.typ, "text": b.text})
				kind := "assistant"
				if b.typ == "reasoning" {
					kind = "reasoning"
				}
				want = append(want, kind+":"+b.text)
			}
		}
		data, _ := json.Marshal(map[string]any{"turn": 1, "step": 2, "message": map[string]any{"role": "assistant", "content": content}})
		s.Apply(ev("x", "assistant/message", 2, string(data)))
		var got []string
		for _, e := range s.Entries {
			text := e.Text
			if e.Kind == Tool {
				text = e.Args
			}
			got = append(got, string(e.Kind)+":"+text)
		}
		if strings.Join(got, " | ") != strings.Join(want, " | ") {
			t.Fatalf("entries\n  %s\nwant\n  %s", strings.Join(got, " | "), strings.Join(want, " | "))
		}
	})
}
