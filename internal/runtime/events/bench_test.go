package events

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// loadStream reads a recorded stream into memory, so a benchmark measures
// folding and not the disk.
func loadStream(b *testing.B, file string) (methods []string, params []json.RawMessage) {
	b.Helper()
	f, err := os.Open(file)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		m, p, _ := strings.Cut(sc.Text(), " ")
		methods = append(methods, m)
		params = append(params, json.RawMessage(p))
	}
	return methods, params
}

// BenchmarkApplyRecordedTurn folds a real dsh turn (testdata/turn.txt).
func BenchmarkApplyRecordedTurn(b *testing.B) {
	methods, params := loadStream(b, "testdata/turn.txt")
	b.ReportAllocs()
	for b.Loop() {
		s := NewSession("s1")
		for i := range methods {
			s.Apply(methods[i], params[i])
		}
	}
}

// streamedReply is one long reply as dsh streams it: a reasoning part and a
// text part in small deltas (as a model's tokens come), then the final
// message.
func streamedReply(deltas int) (methods []string, params []json.RawMessage) {
	add := func(m, p string) {
		methods = append(methods, m)
		params = append(params, json.RawMessage(p))
	}
	add("session.status", `{"sessionId":"s1","status":"running"}`)
	var think, text strings.Builder
	for i := 0; i < deltas; i++ {
		d := fmt.Sprintf("tok%04d ", i%10000)
		think.WriteString(d)
		add("session.event", fmt.Sprintf(`{"sessionId":"s1","event":{"type":"assistant/live-chunk","seq":%d.5,"data":{"turn":1,"step":1,"chunk":{"type":"reasoning-delta","index":0,"text":%q}}}}`, 1, d))
	}
	for i := 0; i < deltas; i++ {
		d := fmt.Sprintf("word%04d ", i%10000)
		text.WriteString(d)
		add("session.event", fmt.Sprintf(`{"sessionId":"s1","event":{"type":"assistant/live-chunk","seq":%d.5,"data":{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":%q}}}}`, 1, d))
	}
	msg, _ := json.Marshal(map[string]any{"turn": 1, "step": 1, "message": map[string]any{"role": "assistant", "content": []map[string]string{
		{"type": "reasoning", "text": think.String()}, {"type": "text", "text": text.String()}}}})
	add("session.event", fmt.Sprintf(`{"sessionId":"s1","event":{"type":"assistant/message","seq":2,"data":%s}}`, msg))
	add("session.event", `{"sessionId":"s1","event":{"type":"turn/end","seq":3,"data":{"reason":{"kind":"completed"}}}}`)
	add("session.status", `{"sessionId":"s1","status":"idle"}`)
	return methods, params
}

// BenchmarkStreamReply folds a reply streamed in 2×N deltas: the per-token
// path of the conversation view while a model writes.
func BenchmarkStreamReply(b *testing.B) {
	for _, n := range []int{500, 4000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			methods, params := streamedReply(n)
			b.ReportAllocs()
			for b.Loop() {
				s := NewSession("s1")
				for i := range methods {
					s.Apply(methods[i], params[i])
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(methods)), "ns/event")
		})
	}
}

// BenchmarkToolOutput folds what a running command prints, as the bridge's
// session.live notifications bring it, line by line.
func BenchmarkToolOutput(b *testing.B) {
	const lines = 4000
	var params []json.RawMessage
	call := `{"sessionId":"s1","event":{"type":"tool/call","seq":1,"data":{"callId":"c1","name":"bash","arguments":"{}"}}}`
	for i := 0; i < lines; i++ {
		params = append(params, json.RawMessage(fmt.Sprintf(`{"sessionId":"s1","kind":"tool-output","callId":"c1","text":"line %05d of the build output\n"}`, i)))
	}
	b.ReportAllocs()
	for b.Loop() {
		s := NewSession("s1")
		s.Apply("session.event", json.RawMessage(call))
		for _, p := range params {
			s.Apply("session.live", p)
		}
	}
}
