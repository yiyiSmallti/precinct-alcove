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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

func autoTestApp(t *testing.T) (*App, *time.Time) {
	t.Helper()
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &credentials.MemorySecrets{}, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, &now
}

func saveTestRule(t *testing.T, a *App, in AutomationInput) localRule {
	t.Helper()
	in.Bot = bots.IndexID
	if in.Prompt == "" {
		in.Prompt = "检查"
	}
	at, err := a.SaveAutomation(in)
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := a.findRuleTrigger(in.Bot, at.ID)
	if !ok {
		t.Fatal("missing trigger")
	}
	r, err := a.loadRule(in.Bot, tr)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func awaitAuto(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("automation timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutomationGracePauseAndOnce(t *testing.T) {
	a, now := autoTestApp(t)
	ctx := context.Background()
	r := saveTestRule(t, a, AutomationInput{Cron: "15 * * * *", TZ: "Asia/Shanghai", Options: AutomationOptions{GraceMinutes: 10}})
	*now = now.Add(3*time.Hour + 20*time.Minute)
	a.tickAuto(ctx, r)
	a.tickAuto(ctx, r)
	rows, _ := a.AutomationHistory(r.Bot, r.Trigger.ID, "", 10)
	if len(rows) != 1 || rows[0].State != board.Queued {
		t.Fatalf("latest missed slot %+v", rows)
	}
	c, _ := a.Board.Get(rows[0].CardID)
	if !strings.Contains(c.Body, "11:15:00+08:00") {
		t.Fatal(c.Body)
	}
	*now = now.Add(90 * time.Minute)
	a.tickAuto(ctx, r)
	rows, _ = a.AutomationHistory(r.Bot, r.Trigger.ID, "", 10)
	if len(rows) != 2 || rows[0].State != "skipped_grace" {
		t.Fatal(rows)
	}
	if err := a.SetAutomationPaused(r.Bot, r.Trigger.ID, true); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(30 * time.Minute)
	if err := a.SetAutomationPaused(r.Bot, r.Trigger.ID, false); err != nil {
		t.Fatal(err)
	}
	a.fireSchedules(ctx)
	rows, _ = a.AutomationHistory(r.Bot, r.Trigger.ID, "", 10)
	if len(rows) != 2 {
		t.Fatalf("paused slot caught up: %v", rows)
	}
	once := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Once: now.Add(time.Minute)}})
	*now = now.Add(time.Minute)
	a.fireSchedules(ctx)
	a.fireSchedules(ctx)
	rows, _ = a.AutomationHistory(once.Bot, once.Trigger.ID, "", 10)
	tr, _ := a.findRuleTrigger(once.Bot, once.Trigger.ID)
	if len(rows) != 1 || !tr.Paused {
		t.Fatalf("once %v, %+v", rows, tr)
	}
}

func TestAutomationPrecheckAndManualBypass(t *testing.T) {
	a, now := autoTestApp(t)
	w, err := a.Workspaces.Create("临时", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := AutomationInput{Bot: bots.IndexID, Prompt: "验收", Workspace: w.ID, Cron: "0 * * * *", Options: AutomationOptions{Precheck: "exit 9"}}
	r := saveTestRule(t, a, in)
	in.ID = r.Trigger.ID
	*now = now.Add(time.Hour)
	a.tickAuto(context.Background(), r)
	awaitAuto(t, func() bool {
		rows, _ := a.AutomationHistory(r.Bot, in.ID, "", 2)
		return len(rows) == 1 && rows[0].State == "skipped_precheck" && strings.Contains(rows[0].Remark, "9")
	})
	c, err := a.TryAutomation(context.Background(), in)
	if err != nil || c.State != board.Queued {
		t.Fatalf("manual %+v %v", c, err)
	}
	if err = a.AutomationAction(context.Background(), r.Bot, in.ID, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = a.AutomationAction(context.Background(), r.Bot, in.ID, c.ID, true); err != nil {
		t.Fatal(err)
	}
	rows, next := a.AutomationHistory(r.Bot, in.ID, "", 2)
	more, end := a.AutomationHistory(r.Bot, in.ID, next, 2)
	if len(rows) != 2 || next == "" || len(more) != 1 || end != "" || rows[1].CardID == more[0].CardID {
		t.Fatalf("pagination %+v %+v", rows, more)
	}
}

func TestAutomationHookSignatureFiltersAndResults(t *testing.T) {
	a, now := autoTestApp(t)
	deliveries := make(chan string, 2)
	result := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		deliveries <- string(data)
	}))
	defer result.Close()
	secret := "fake-hook-key-for-tests"
	r := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "webhook", Results: "webhook", Contains: "READY", From: "@kai", Except: "bot"}, Token: secret, ResultURL: result.URL + "/secret-path"})
	for _, p := range []string{a.automationsPath(), a.autoPath("rules", r.Revision)} {
		b, err := os.ReadFile(p)
		if err != nil || strings.Contains(string(b), secret) || strings.Contains(string(b), "secret-path") {
			t.Fatal("secret leak", err)
		}
	}
	ctx := context.Background()
	call := func(body, key string, at time.Time) int {
		req := httptest.NewRequest("POST", hookURL(r.Trigger.ID), strings.NewReader(body))
		stamp := fmt.Sprint(at.Unix())
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(stamp + "." + body))
		req.Header.Set("X-Alcove-Timestamp", stamp)
		req.Header.Set("X-Alcove-Signature", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		w := httptest.NewRecorder()
		a.autoHook(ctx).ServeHTTP(w, req)
		return w.Code
	}
	body := `{"actor":"Kai","text":"ready"}`
	if call(body, "bad", *now) != 401 || call(body, secret, now.Add(-time.Hour)) != 401 || call(`{"actor":"bot","text":"ready"}`, secret, *now) != 204 || call(body, secret, *now) != 202 || call(body, secret, *now) != 409 {
		t.Fatal("invalid webhook handling")
	}
	saveTestRule(t, a, AutomationInput{ID: r.Trigger.ID, Prompt: "新的任务", Options: r.AutomationOptions})
	if call(body, secret, *now) != 409 {
		t.Fatal("edit allowed signed replay")
	}
	list, _ := a.Board.List()
	if len(list) != 1 || !strings.Contains(list[0].Body, "外部事件数据") {
		t.Fatal(list)
	}
	_, err := a.Board.Update(list[0].ID, func(c *board.Card) error {
		c.State = board.Done
		c.Note = "finished"
		c.Runs = []board.Run{{Tokens: 17}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a.pumpAutoResults(ctx)
	a.pumpAutoResults(ctx)
	awaitAuto(t, func() bool {
		a.bots.auto.mu.Lock()
		defer a.bots.auto.mu.Unlock()
		return len(a.bots.auto.pending) == 0
	})
	if len(deliveries) != 1 {
		t.Fatal("result not delivered exactly once")
	}
	data := <-deliveries
	if !strings.Contains(data, "finished") || !strings.Contains(data, "17") {
		t.Fatal(data)
	}
}

func TestAutomationEventSources(t *testing.T) {
	a, now := autoTestApp(t)
	ctx := context.Background()
	rule := saveTestRule(t, a, AutomationInput{Options: AutomationOptions{Event: "github.watch", Place: "https://github.com/owner/repo/pull/12"}})
	if rule.Place != "owner/repo" || rule.Subject != "12" || !rule.Once.Equal(now.Add(2*time.Hour)) {
		t.Fatal(rule)
	}
	gh := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "api" {
			return []byte("[]"), nil
		}
		if args[1] != "view" || args[2] != "12" {
			t.Fatalf("bad gh args %v", args)
		}
		return []byte(`{"number":12,"state":"OPEN","reviews":[{"id":"review","author":{"login":"Reviewer"},"body":"fix","state":"CHANGES_REQUESTED"}]}`), nil
	}
	ev, err := githubEvents(ctx, rule, gh)
	if err != nil || len(ev) != 1 || ev[0].Actor != "Reviewer" {
		t.Fatal(ev, err)
	}
	if err = a.acceptEvents(ctx, rule, autoCursor{Seen: map[string]string{}}, ev); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(3 * time.Hour)
	a.tickAuto(ctx, rule)
	rows, _ := a.AutomationHistory(rule.Bot, rule.Trigger.ID, "", 10)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "linear-test" {
			t.Error("missing token")
		}
		io.WriteString(w, `{"data":{"viewer":{"id":"me"},"issues":{"nodes":[{"id":"x","identifier":"OPS-4","project":{"id":"demo","name":"Pilot"},"title":"bug","assignee":{"id":"me","name":"Kai"}}]}}}`)
	}))
	defer srv.Close()
	ev, err = linearEvents(ctx, localRule{AutomationOptions: AutomationOptions{Event: "linear.assigned", Place: "OPS", Project: "Pilot"}}, "linear-test", time.Time{}, srv.URL)
	if err != nil || len(ev) != 1 || ev[0].Subject != "OPS-4" || ev[0].Actor != "Kai" {
		t.Fatal(ev, err)
	}
	for _, tc := range []struct{ event, data, subject string }{
		{"github.tag", `[{"name":"v1","commit":{"sha":"a"}}]`, "v1"},
		{"github.issue_opened", `[{"id":42,"number":21},{"id":1,"pull_request":{}}]`, "21"},
		{"github.pr_opened", `[{"id":42,"number":20}]`, "20"},
		{"github.ci_failed", `{"workflow_runs":[{"id":1,"conclusion":"failure","pull_requests":[{"number":20}]}]}`, "20"},
		{"github.comment", `[{"id":1,"issue_url":"https://example.invalid/issues/20"}]`, "20"},
	} {
		events, err := githubEvents(ctx, localRule{AutomationOptions: AutomationOptions{Event: tc.event, Place: "a/b"}}, func(_ context.Context, args ...string) ([]byte, error) {
			if strings.Contains(args[1], "pulls/comments") {
				return []byte("[]"), nil
			}
			return []byte(tc.data), nil
		})
		if err != nil || len(events) != 1 || events[0].Subject != tc.subject {
			t.Error(tc.event, events, err)
		}
	}
}

func TestAutomationFileBaseline(t *testing.T) {
	a, _ := autoTestApp(t)
	w, err := a.Workspaces.Create("测试", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := saveTestRule(t, a, AutomationInput{Workspace: w.ID, Options: AutomationOptions{Event: "file", Place: "*.go"}})
	poll := func() {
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
	for _, name := range []string{"old.go", "skip.txt", "new.go"} {
		if err = os.WriteFile(filepath.Join(w.Dir, name), []byte("package example"), 0600); err != nil {
			t.Fatal(err)
		}
		poll()
	}
	poll()
	list, _ := a.Board.List()
	if len(list) != 1 || !strings.Contains(list[0].Body, "new.go") {
		t.Fatal(list)
	}
}

func TestAutomationChatNotify(t *testing.T) {
	a, _ := autoTestApp(t)
	c := board.Card{ID: "test", Assignee: bots.IndexID, State: board.Done, Title: "任务", Deliverable: &board.Deliverable{Summary: "完成了"}}
	called := false
	a.cfg.Notify = func(title, body string) { called = title == c.Title && body == "完成了" }
	for _, dest := range []string{"chat", "notify"} {
		if err := a.sendAutoResult(context.Background(), autoDelivery{Results: dest}, c); err != nil {
			t.Fatal(err)
		}
	}
	conv, err := a.conversation(a.Identity.ID, c.Assignee)
	if !called || err != nil || len(conv.Messages) != 1 {
		t.Fatal(called, err, conv)
	}
	b, _ := json.Marshal(AutomationInput{Token: "key123", ResultURL: "secret123"})
	if strings.Contains(string(b), "123") {
		t.Fatal("input secret exposed")
	}
}

func TestAutomationRecursiveFiles(t *testing.T) {
	pattern := strings.Split("src/**/test/**/*.go", "/")
	for name, want := range map[string]bool{"src/test/a.go": true, "src/a/b/test/c/name.go": true, "src/a/test/z.md": false, "test/a.go": false, "src/test.go": false} {
		if matchAutoFile(pattern, name) != want {
			t.Errorf("unexpected file selection %s", name)
		}
	}
}
