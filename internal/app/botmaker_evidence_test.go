package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestTrialSkillEvidence(t *testing.T) {
	const bot = bots.TrialPrefix + "test"
	const session = "orchestrator-test"
	dir := t.TempDir()
	trial := &trialRun{skills: trialSkillReads{trigger: "chat-x5-3-2"}}
	trial.info.Dir = dir
	a := &App{}
	a.botLive.bots = map[string]string{"rt": bot, "other": bot}
	a.maker.trials = map[string]*trialRun{bot: trial}
	send := func(rt, sid, kind string, data any) {
		t.Helper()
		params, err := json.Marshal(map[string]any{"sessionId": sid, "event": map[string]any{"type": kind, "data": data}})
		if err != nil {
			t.Fatal(err)
		}
		a.botLiveEvent(rt, alrt.Event{Method: "session.event", Params: params})
	}
	start := func(id string) {
		send("rt", session, "user/message", map[string]any{"content": []any{map[string]string{"type": "text", "text": "[Alcove · 12-22 21:00 · trigger_id " + id + "]\nrequest"}}})
	}
	call := func(id string) {
		send("rt", session, "tool/call", map[string]string{"callId": id, "name": "skill", "arguments": `{"name":"plain"}`})
	}
	result := func(rt, sid, id, path string, failed bool) {
		text, _ := json.Marshal(map[string]string{"dir": path, "content": "PRIVATE DATA"})
		send(rt, sid, "tool/result", map[string]any{"message": map[string]any{"toolCallId": id, "toolName": "skill", "isError": failed, "content": []any{map[string]string{"type": "text", "text": string(text)}}}})
	}
	path := filepath.Join(dir, "skills", "plain")
	start("chat-x5-3-1")
	call("before")
	start("chat-x5-3-2")
	result("rt", session, "before", path, false)
	call("failed")
	result("rt", session, "failed", path, true)
	call("outside")
	result("rt", session, "outside", t.TempDir(), false)
	call("ok")
	result("rt", session, "different", path, false)
	result("other", session, "ok", path, false)
	result("rt", "orchestrator-else", "ok", path, false)
	if len(trial.skills.read) != 0 {
		t.Fatal("unverified read", trial.skills.read)
	}
	result("rt", session, "ok", path, false)
	call("again")
	result("rt", session, "again", path, false)
	if !slices.Equal(trial.skills.read, []string{"plain"}) {
		t.Fatal(trial.skills.read)
	}
	report := trialMarkdown(bots.Def{}, &bots.TrialReport{Cases: []bots.TrialCase{{SkillsRead: trial.skills.read, Evidence: "answer"}}})
	if !strings.Contains(report, "plain") || !strings.Contains(report, "answer") || strings.Contains(report, "PRIVATE DATA") || strings.Contains(report, dir) {
		t.Fatal(report)
	}
	trial.skills = trialSkillReads{trigger: "chat-x5-3-3"}
	start("chat-x5-3-3")
	call("late")
	start("chat-x5-3-4")
	result("rt", session, "late", path, false)
	if len(trial.skills.read) != 0 {
		t.Fatal("leaked evidence across examples")
	}
}
