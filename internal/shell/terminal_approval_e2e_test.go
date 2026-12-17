//go:build e2e

package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Two same-tool cards can precede the transcript follower. Both answers are
// left to the terminal. One tool ran and reported a filesystem error, while
// the other was refused by the user.
func TestWindowTerminalApprovalCorrelatesResults(t *testing.T) {
	a, err := app.New(app.Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s := New(a)
	defer s.saves.pending.Wait()
	defer s.inboxSaves.Wait()
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "term-approval"
	path := filepath.Join(w.Dir, "transcript.jsonl")
	rec := &termsess.Records{Dir: a.TerminalDir(id)}
	gen := 1
	stop := make(chan struct{})
	tk := &taskView{meta: tasks.Task{ID: id, Terminal: &tasks.Terminal{Program: termsess.Claude, RepoSession: "repo", Transcript: path}},
		term:    &termState{term: &vterm.Terminal{}, gen: gen, run: gen, dir: w.Dir, rec: rec, conv: termsess.NewConversation(termsess.Claude)},
		session: events.NewSession(id)}
	v := &wsView{ws: *w}
	for _, payload := range []string{
		`{"tool_name":"Bash","tool_use_id":"first","tool_input":{"command":"cat private.txt"}}`,
		`{"tool_name":"Bash","tool_use_id":"second","tool_input":{"command":"cat other.txt"}}`,
	} {
		s.mu.Lock()
		s.terminalHook(v, tk, gen, &termsess.Hook{Event: "PermissionRequest", Payload: json.RawMessage(payload)})
		card := v.approvals[len(v.approvals)-1]
		card.answer <- answerInTerminal
		s.mu.Unlock()
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	wait("both terminal answers", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(tk.term.pending) == 2
	})
	const transcript = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"first","name":"Bash","input":{"command":"cat private.txt"}},{"type":"tool_use","id":"second","name":"Bash","input":{"command":"cat other.txt"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"first","content":"cat: private.txt: Permission denied","is_error":true}]}}
{"type":"user","toolDenialKind":"user-rejected","message":{"content":[{"type":"tool_result","tool_use_id":"second","content":"The tool use was rejected.","is_error":true}]}}
`
	if err := os.WriteFile(path, []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.followTranscript(v, tk, gen, stop); close(done) }()
	close(stop)
	<-done
	s.saves.pending.Wait()
	ds, err := termsess.Decisions(rec.Dir)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[string]string{}
	for _, d := range ds {
		var input struct{ Command string }
		if err := json.Unmarshal(d.Input, &input); err != nil {
			t.Fatal(err)
		}
		outcomes[input.Command] = d.Outcome
	}
	if len(ds) != 2 || outcomes["cat private.txt"] != "allow" || outcomes["cat other.txt"] != "deny" {
		t.Fatalf("decision outcomes by command: %v (%d rows)", outcomes, len(ds))
	}
}
