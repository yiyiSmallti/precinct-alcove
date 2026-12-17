package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A file run that writes matching files must not start another run of the
// same rule, and when it ends what it wrote becomes the new baseline.
func TestAutomationFileOwnChangesBlockAndFold(t *testing.T) {
	a, _ := autoTestApp(t)
	w, err := a.Workspaces.Create("测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := saveTestRule(t, a, AutomationInput{Workspace: w.ID, Options: AutomationOptions{Event: "file", Place: "*.go"}})
	poll := func() {
		t.Helper()
		cur, err := a.cursor(r)
		if err != nil {
			t.Fatal(err)
		}
		events, err := a.pollAuto(ctx, r, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.acceptEvents(ctx, r, cur, events); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w.Dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cards := func() []board.Card {
		t.Helper()
		list, err := a.Board.List()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}

	write("a.go", "package example\n")
	poll() // first scan is the baseline
	if got := len(cards()); got != 0 {
		t.Fatalf("%d runs on the baseline", got)
	}
	write("a.go", "package example\n// owner changed a\n")
	poll()
	list := cards()
	if len(list) != 1 {
		t.Fatalf("first change started %d runs", len(list))
	}
	first := list[0]

	// The run is still going and writes matching files itself: scans during it
	// must neither start another run nor queue one.
	write("a.go", "package example\n// executor changed a\n")
	write("b.go", "package example\n// executor added b\n")
	poll()
	poll()
	if got := len(cards()); got != 1 {
		t.Fatalf("own changes started %d runs", got)
	}
	cur, err := a.cursor(r)
	if err != nil {
		t.Fatal(err)
	}
	if !cur.Hold || len(cur.Queue) != 0 {
		t.Fatalf("while running: %+v", cur)
	}

	// Ending the run folds everything it wrote into the baseline.
	if _, err := a.Board.Update(first.ID, func(c *board.Card) error {
		c.State = board.Done
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	if got := len(cards()); got != 1 {
		t.Fatalf("changes made during the run retriggered it: %d runs", got)
	}
	cur, err = a.cursor(r)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Hold || cur.Seen["b.go"] == "" {
		t.Fatalf("run changes were not folded into the baseline: %+v", cur)
	}

	// A later change by someone else is still noticed.
	write("b.go", "package example\n// owner changed b again\n")
	poll()
	list = cards()
	var second *board.Card
	for i := range list {
		if list[i].ID != first.ID {
			second = &list[i]
		}
	}
	if len(list) != 2 || second == nil || !strings.Contains(second.Body, "b.go") {
		t.Fatalf("later change: %+v", list)
	}

	// A trial that finishes before the next poll also folds what it wrote.
	trial, err := a.TryAutomation(ctx, AutomationInput{ID: r.Trigger.ID, Bot: bots.IndexID, Prompt: "试跑", Workspace: w.ID, Options: AutomationOptions{Event: "file", Place: "*.go"}})
	if err != nil {
		t.Fatal(err)
	}
	write("b.go", "package example\n// trial changed b\n")
	if _, err := a.Board.Update(trial.ID, func(c *board.Card) error {
		c.State = board.Done
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	if got := len(cards()); got != 3 {
		t.Fatalf("trial changes retriggered the rule: %d runs", got)
	}
}

// Linear's own account changing an issue must not start the rule again, just
// like gh's own account on GitHub.
func TestAutomationLinearOwnActionsDoNotTrigger(t *testing.T) {
	at := "2026-05-20T00:01:00Z"
	issue := fmt.Sprintf(`"id":"i1","identifier":"OPS-1","title":"自己的问题","createdAt":"2020-01-01T00:00:00Z","team":{"key":"OPS"},"creator":{"id":"me","name":"我"},"assignee":{"id":"me","name":"我"},"history":{"nodes":[{"id":"h1","createdAt":%q,"actor":{"id":"me","name":"我"},"fromState":{"id":"s1"},"toState":{"id":"s2","name":"完成"},"toAssignee":{"id":"me"}}]}`, at)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var q struct{ Query string }
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			t.Error(err)
		}
		if strings.Contains(q.Query, "notifications(") {
			fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"notifications":{"nodes":[{"id":"n1","type":"issueMention","createdAt":%q,"actor":{"id":"me","name":"我"},"issue":{%s}}]}}}`, at, issue)
			return
		}
		fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"issues":{"nodes":[{%s}]}}}`, issue)
	}))
	defer srv.Close()
	for _, event := range []string{"linear.issue_created", "linear.issue_moved", "linear.assigned", "linear.mentioned"} {
		r, cur, now := takeRule(event)
		r.Place = "OPS"
		events, err := linearEvents(t.Context(), r, "key", cur.since(), srv.URL)
		if err != nil {
			t.Fatal(event, err)
		}
		if len(events) == 0 || !events[0].Self {
			t.Fatalf("%s own event not marked: %+v", event, events)
		}
		c := *cur
		c.take(r, events, now.Add(2*time.Minute))
		if len(c.Queue) != 0 {
			t.Fatalf("%s own event queued a run: %+v", event, c.Queue)
		}
	}
}
