package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
)

func TestAutomationOwnGitHubEventsStartNothing(t *testing.T) {
	a, now := autoTestApp(t)
	ctx := t.Context()
	user := `{"login":"Owner"}`
	at := now.Add(time.Second).Format(time.RFC3339)
	body := fmt.Sprintf(`[{"id":1,"created_at":%q,"user":{"login":"owner"},"body":"自动回复"},{"id":2,"created_at":%q,"user":{"login":"guest"},"body":"问题"}]`, at, at)
	gh := func(_ context.Context, args ...string) ([]byte, error) {
		switch {
		case args[1] == "user":
			return []byte(user), nil
		case strings.Contains(args[1], "pulls/comments"):
			return []byte("[]"), nil
		}
		return []byte(body), nil
	}
	runs := func(r localRule) int {
		t.Helper()
		events, err := ownedGitHubEvents(ctx, r, gh)
		if err != nil {
			t.Fatal(err)
		}
		cur, err := a.cursor(r)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.acceptEvents(ctx, r, cur, events); err != nil {
			t.Fatal(err)
		}
		rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 10)
		return len(rows)
	}
	for _, tc := range []struct {
		o    AutomationOptions
		want int
	}{
		{AutomationOptions{Event: "github.comment"}, 1},
		{AutomationOptions{Event: "github.comment", From: "owner"}, 0},
		{AutomationOptions{Event: "github.pr_opened"}, 1},
		{AutomationOptions{Event: "github.pr_opened", IncludeSelf: true}, 2},
	} {
		tc.o.Place = "a/b"
		r := saveTestRule(t, a, AutomationInput{Options: tc.o})
		for poll := range 2 {
			if got := runs(r); got != tc.want {
				t.Errorf("%+v: %d runs after poll %d", tc.o, got, poll)
			}
		}
	}
	user = "[]"
	if _, err := ownedGitHubEvents(ctx, localRule{AutomationOptions: AutomationOptions{Event: "github.comment", Place: "a/b"}}, gh); err == nil {
		t.Fatal("read events without knowing whose account it is")
	}
}

// takeRule is a rule and its cursor as an app running all along has them.
func takeRule(event string) (localRule, *autoCursor, time.Time) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	return localRule{AutomationOptions: AutomationOptions{Event: event, GraceMinutes: 60}, Created: now}, &autoCursor{Last: now}, now
}

func TestAutomationRemembersEventsOffThePage(t *testing.T) {
	r, cur, now := takeRule("github.review")
	review := autoEvent{Key: "r1", Version: "APPROVED", At: now.Add(time.Minute)}
	for i, events := range [][]autoEvent{{review}, {{Key: "r2", Version: "x", At: now.Add(2 * time.Minute)}}, {review}} {
		now = now.Add(3 * time.Minute)
		cur.take(r, events, now)
		if want := min(2, i+1); len(cur.Queue) != want {
			t.Fatalf("poll %d: %d queued", i, len(cur.Queue))
		}
	}
	review.Version = "DISMISSED"
	cur.take(r, []autoEvent{review}, now.Add(time.Minute))
	if len(cur.Queue) != 3 || cur.Queue[2].Missed {
		t.Fatal("a new state of an old review", cur.Queue)
	}
	// Past the cap old events go, and the baseline keeps them from returning.
	cur.Queue = nil
	for i := range autoSeenMax + 1 {
		k := fmt.Sprint("old", i)
		cur.Seen[k], cur.At[k] = "1", now
	}
	old := now
	now = now.Add(60 * 24 * time.Hour)
	cur.Polled = now.Add(-time.Minute)
	cur.take(r, nil, now)
	if len(cur.Seen) > 10 {
		t.Fatal("never pruned", len(cur.Seen))
	}
	cur.take(r, []autoEvent{review, {Key: "old7", Version: "1", At: old}}, now)
	if len(cur.Queue) != 0 {
		t.Fatal("a pruned event came back", cur.Queue)
	}
}

func TestAutomationEventGrace(t *testing.T) {
	a, now := autoTestApp(t)
	r := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "github.comment", Place: "a/b", GraceMinutes: 60}})
	accept := func(events ...autoEvent) {
		t.Helper()
		cur, err := a.cursor(r)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.acceptEvents(t.Context(), r, cur, events); err != nil {
			t.Fatal(err)
		}
	}
	accept()
	*now = now.Add(72 * time.Hour)
	accept(autoEvent{Key: "1", Version: "1", Text: "两天前", At: now.Add(-48 * time.Hour)}, autoEvent{Key: "2", Version: "1", Text: "昨天", At: now.Add(-24 * time.Hour)}, autoEvent{Key: "3", Version: "1", Text: "刚才", At: now.Add(-30 * time.Minute)})
	rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 10)
	states := map[string]int{}
	for _, row := range rows {
		states[row.State]++
		c, _ := a.Board.Get(row.CardID)
		if missed := row.State == "skipped_grace"; missed != strings.Contains(c.Body, "错过 2 个事件") || missed == strings.Contains(c.Body, "刚才") {
			t.Error(row.State, c.Body)
		}
	}
	if states["skipped_grace"] != 1 || states[board.Queued] != 1 {
		t.Fatal(states)
	}
	// Tags carry no time: after a gap longer than the grace it cannot be known
	// that one is recent.
	tag, cur, at := takeRule("github.tag")
	cur.take(tag, nil, at)
	cur.take(tag, []autoEvent{{Key: "v1", Version: "a"}}, at.Add(time.Minute))
	cur.take(tag, []autoEvent{{Key: "v1", Version: "a"}, {Key: "v2", Version: "b"}}, at.Add(48*time.Hour))
	if len(cur.Queue) != 2 || cur.Queue[0].Missed || !cur.Queue[1].Missed {
		t.Fatal(cur.Queue)
	}
}

func TestAutomationWatchWaitsForEveryCheck(t *testing.T) {
	r, cur, now := takeRule("github.watch")
	r.Once = now.Add(time.Hour)
	poll := func(raw string) int {
		t.Helper()
		var pr prActivity
		if err := json.Unmarshal([]byte(raw), &pr); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		cur.Done = false
		cur.take(r, pr.states(), now)
		n := len(cur.Queue)
		cur.Queue = nil
		return n
	}
	const done, fail, running = `{"name":"a","status":"COMPLETED","conclusion":"SUCCESS"}`, `{"name":"b","status":"COMPLETED","conclusion":"FAILURE"}`, `{"name":"b","status":"IN_PROGRESS"}`
	for i, step := range []struct {
		raw  string
		want int
	}{
		{`{"state":"OPEN","mergeable":"MERGEABLE","statusCheckRollup":[{"name":"a","status":"QUEUED"},` + running + `]}`, 0},
		{`{"state":"OPEN","mergeable":"MERGEABLE","statusCheckRollup":[` + done + `,` + running + `]}`, 0},
		{`{"state":"OPEN","mergeable":"MERGEABLE","statusCheckRollup":[` + done + `,` + fail + `]}`, 1},
		{`{"state":"OPEN","mergeable":"UNKNOWN","statusCheckRollup":[` + done + `,` + fail + `]}`, 0},
		{`{"state":"OPEN","mergeable":"CONFLICTING"}`, 1},
		{`{"state":"OPEN","mergeable":"UNKNOWN"}`, 0},
		{`{"state":"OPEN","mergeable":"CONFLICTING"}`, 0},
		{`{"state":"OPEN","mergeable":"MERGEABLE"}`, 0},
		{`{"state":"OPEN","mergeable":"CONFLICTING"}`, 1},
		{`{"state":"MERGED","mergeable":"UNKNOWN"}`, 1},
	} {
		if got := poll(step.raw); got != step.want {
			t.Errorf("step %d: %d runs", i, got)
		}
	}
}

// An issue from years ago is assigned and moved now, and someone is mentioned
// on it; the issues span two pages.
func TestAutomationLinearHistoryAndMentions(t *testing.T) {
	r, cur, now := takeRule("linear.assigned")
	r.Place = "OPS"
	at := now.Add(time.Minute).Format(time.RFC3339)
	before := now.Add(-time.Hour).Format(time.RFC3339)
	issue := fmt.Sprintf(`"identifier":"OPS-1","title":"旧问题","createdAt":"2020-01-01T00:00:00Z","team":{"key":"OPS"},"assignee":{"id":"me"},"history":{"nodes":[
		{"id":"h1","createdAt":%q,"actor":{"id":"k","name":"Kai"},"toAssignee":{"id":"me"}},
		{"id":"h2","createdAt":%q,"actor":{"id":"k","name":"Kai"},"fromState":{"id":"s1"},"toState":{"id":"s2","name":"完成"}},
		{"id":"h3","createdAt":%q,"fromState":{"id":"s0"},"toState":{"id":"s1"}}]}`, at, at, before)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var q struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			t.Error(err)
		}
		if strings.Contains(q.Query, "notifications(") {
			fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"notifications":{"nodes":[
				{"id":"n1","type":"issueCommentMention","createdAt":%q,"actor":{"name":"Kai"},"issue":{"id":"i1",%s},"comment":{"body":"@me 看看","url":"https://linear.app/c"}},
				{"id":"n2","type":"issueMention","createdAt":%q,"issue":{"id":"i9","identifier":"WEB-1","team":{"key":"WEB"}}},
				{"id":"n3","type":"issueAssignedToYou","createdAt":%q,"issue":{"id":"i1",%s}}]}}}`, at, issue, at, at, issue)
			return
		}
		if after, _ := q.Variables["after"].(string); after == "" {
			io.WriteString(w, `{"data":{"viewer":{"id":"me"},"issues":{"pageInfo":{"hasNextPage":true,"endCursor":"p2"},"nodes":[]}}}`)
			return
		}
		fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"issues":{"nodes":[{"id":"i1",%s}]}}}`, issue)
	}))
	defer srv.Close()
	for event, want := range map[string]string{"linear.assigned": "旧问题", "linear.issue_moved": "完成", "linear.mentioned": "@me 看看"} {
		r.Event = event
		c := *cur
		for range 2 {
			events, err := linearEvents(t.Context(), r, "key", c.since(), srv.URL)
			if err != nil {
				t.Fatal(event, err)
			}
			c.take(r, events, now.Add(2*time.Minute))
		}
		if len(c.Queue) != 1 || !strings.Contains(c.Queue[0].Note, want) || !strings.Contains(c.Queue[0].Note, "Kai") || c.Queue[0].Missed {
			t.Errorf("%s: %+v", event, c.Queue)
		}
	}
}

func TestAutomationSecretsGoWithTheirRule(t *testing.T) {
	a, _ := autoTestApp(t)
	hits := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { hits <- r.URL.Path }))
	defer srv.Close()
	has := func(key string) bool { _, err := a.Creds.Secrets.Get(key); return err == nil }
	in := AutomationInput{Options: AutomationOptions{Event: "webhook", Results: "webhook"}, Token: "first-signing-key", ResultURL: srv.URL + "/one"}
	first := saveTestRule(t, a, in)
	// A run is on its way when both are replaced: it still reports to the
	// address it started with.
	if err := a.updateAuto(t.Context(), first, func(cur *autoCursor) (bool, error) {
		cur.queue(autoQueued{Note: "调用"})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.Token, in.ResultURL = first.Trigger.ID, "second-signing-key", srv.URL+"/two"
	second := saveTestRule(t, a, in)
	if has(first.TokenKey) || !has(first.URLKey) || !has(second.TokenKey) || !has(second.URLKey) {
		t.Fatal("after rotation", has(first.TokenKey), has(first.URLKey))
	}
	list, err := a.Board.List()
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if _, err := a.Board.Update(list[0].ID, func(c *board.Card) error { c.State = board.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	a.pumpAutoResults(t.Context())
	awaitAuto(t, func() bool { return !has(first.URLKey) })
	if got := <-hits; got != "/one" {
		t.Fatal("delivered to", got)
	}
	awaitAuto(t, func() bool { _, err := os.Stat(a.autoPath("rules", first.Revision)); return os.IsNotExist(err) })
	// Editing without new secrets keeps them.
	in.Token, in.ResultURL, in.Prompt = "", "", "别的"
	third := saveTestRule(t, a, in)
	if third.TokenKey != second.TokenKey || !has(third.TokenKey) || !has(third.URLKey) {
		t.Fatal("the edit lost the secrets")
	}
	// A save cut short left its rule and secret; the next start finds them.
	stray := localRule{Bot: bots.IndexID, Revision: "stray", TokenKey: "automation-event-stray"}
	if err := fsutil.WriteJSON(a.autoPath("rules", stray.Revision), stray, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.Secrets.Set(stray.TokenKey, []byte("x")); err != nil {
		t.Fatal(err)
	}
	a.sweepAutomations()
	if has(stray.TokenKey) || !has(third.TokenKey) {
		t.Fatal("startup sweep")
	}
	if err := a.RemoveAutomation(third.Bot, third.Trigger.ID); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"rules", "events", "history"} {
		if left, _ := os.ReadDir(filepath.Join(a.Layout.Root, "board", "automation", dir)); len(left) > 0 {
			t.Error("left in", dir, left)
		}
	}
	if has(third.TokenKey) || has(third.URLKey) {
		t.Fatal("secrets outlive the automation")
	}
}

// The client goes away after events are accepted, with one of them started.
func TestAutomationEventsStartOnceAcrossExit(t *testing.T) {
	a, now := autoTestApp(t)
	r := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "github.comment", Place: "a/b"}})
	*now = now.Add(time.Minute)
	events := []autoEvent{{Key: "1", Version: "1", Text: "甲", At: *now}, {Key: "2", Version: "1", Text: "乙", At: *now}}
	gone, exit := context.WithCancel(context.Background())
	exit()
	cur, _ := a.cursor(r)
	if err := a.acceptEvents(gone, r, cur, events); err == nil {
		t.Fatal("started while exiting")
	}
	cur, _ = a.cursor(r)
	if len(cur.Queue) != 2 || len(cur.Seen) != 2 {
		t.Fatalf("not saved before starting: %+v", cur)
	}
	if err := a.startQueued(t.Context(), r, r.Trigger, cur.Queue[0]); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := a.updateAuto(t.Context(), r, nil); err != nil {
			t.Fatal(err)
		}
		cur, _ = a.cursor(r)
		if err := a.acceptEvents(t.Context(), r, cur, events); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := a.Board.List()
	if len(list) != 2 || list[0].Body == list[1].Body {
		t.Fatalf("%d runs", len(list))
	}

	// A signed call accepted as the client exits is not lost and not run twice.
	const key = "fake-hook-key-for-tests"
	hook := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "webhook"}, Token: key})
	call := func(ctx context.Context) int {
		stamp := fmt.Sprint(now.Unix())
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(stamp + ".hi"))
		req := httptest.NewRequest("POST", hookURL(hook.Trigger.ID), strings.NewReader("hi"))
		req.Header.Set("X-Alcove-Timestamp", stamp)
		req.Header.Set("X-Alcove-Signature", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		w := httptest.NewRecorder()
		a.autoHook(ctx).ServeHTTP(w, req)
		return w.Code
	}
	if got := call(gone); got != 202 {
		t.Fatal("the accepted call was answered", got)
	}
	if got := call(t.Context()); got != 409 {
		t.Fatal("the replay was answered", got)
	}
	a.tickAuto(t.Context(), hook)
	a.tickAuto(t.Context(), hook)
	if rows, _ := a.AutomationHistory(hook.Bot, hook.Trigger.ID, "", 5); len(rows) != 1 {
		t.Fatal(rows)
	}
}

// When what was decided cannot be saved, nothing starts.
func TestAutomationUnsavedEventStartsNothing(t *testing.T) {
	a, now := autoTestApp(t)
	r := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "github.comment", Place: "a/b"}})
	cur, err := a.cursor(r)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(a.autoPath("events", r.cursorID()))
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil { // a file where the folder belongs
		t.Fatal(err)
	}
	if err := a.acceptEvents(t.Context(), r, cur, []autoEvent{{Key: "1", Version: "1", At: now.Add(time.Second)}}); err == nil {
		t.Fatal("reported as accepted")
	}
	if list, _ := a.Board.List(); len(list) != 0 {
		t.Fatal("started a run it will start again", list)
	}
}

func TestAutomationIndexResultOpensInHerPage(t *testing.T) {
	a, _ := autoTestApp(t)
	var plugin string
	var item struct{ ID, Kind, Text, TS string }
	a.cfg.Inbox = func(name string, raw json.RawMessage) error {
		plugin = name
		return json.Unmarshal(raw, &item)
	}
	c := board.Card{ID: "run", Assignee: bots.IndexID, State: board.Done, Title: "晨报", Note: "写好了"}
	send := func() int {
		t.Helper()
		if err := a.sendAutoResult(t.Context(), autoDelivery{Results: "chat"}, c); err != nil {
			t.Fatal(err)
		}
		conv, _ := a.conversation(a.Identity.ID, bots.IndexID)
		return len(conv.Messages)
	}
	installed := func(recs ...host.Installed) {
		t.Helper()
		list := map[string]host.Installed{}
		for _, rec := range recs {
			list[rec.Name] = rec
		}
		if err := fsutil.WriteJSON(filepath.Join(a.Plugins.Dir, "installed.json"), list, 0600); err != nil {
			t.Fatal(err)
		}
	}
	installed(host.Installed{Name: "@precinct/daily", Assistant: true, Capabilities: []string{"inbox"}})
	if n := send(); n != 0 || plugin != "@precinct/daily" || item.Kind != "message" || item.ID == "" || item.TS == "" || !strings.Contains(item.Text, "写好了") {
		t.Fatalf("%d %q %+v", n, plugin, item)
	}
	installed()
	if n := send(); n != 1 {
		t.Fatal("with no assistant plugin her bot conversation is the page", n)
	}
}

func TestAutomationNotifyUnavailable(t *testing.T) {
	a, _ := autoTestApp(t)
	a.cfg.Notify, a.cfg.CanNotify = func(string, string) { t.Error("notified") }, func() bool { return false }
	if err := a.sendAutoResult(t.Context(), autoDelivery{Results: "notify"}, board.Card{Title: "x"}); err == nil {
		t.Fatal("reported a notification nobody saw")
	}
}
