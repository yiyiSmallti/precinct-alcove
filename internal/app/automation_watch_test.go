package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// fakeGHAPI answers `gh api -i` as GitHub would: with an ETag, and with 304
// and no body when asked If-None-Match for the same one.
type fakeGHAPI struct {
	bodies map[string]string // by path
	asked  []string
	conds  int
}

func (f *fakeGHAPI) run(_ context.Context, args ...string) (string, error) {
	f.asked = append(f.asked, strings.Join(args, " "))
	if args[0] != "api" {
		return "", errors.New("unexpected " + args[0])
	}
	if args[1] == "user" {
		return `{"login":"owner"}`, nil
	}
	path := args[2]
	body, ok := f.bodies[path]
	if !ok {
		return "HTTP/2.0 404 Not Found\r\n\r\n{}", errors.New("exit 1")
	}
	etag := fmt.Sprintf(`W/"%x"`, len(body)*31+strings.Count(body, "id"))
	if i := slices.Index(args, "-H"); i > 0 && args[i+1] == "If-None-Match: "+etag {
		f.conds++
		return "HTTP/2.0 304 Not Modified\r\nEtag: " + etag + "\r\n\r\n", errors.New("exit 1")
	}
	return "HTTP/2.0 200 OK\r\nEtag: " + etag + "\r\nX-Ratelimit-Limit: 5000\r\nX-Ratelimit-Remaining: 4999\r\n\r\n" + body, nil
}

func TestAutomationGitHubConditionalPolls(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	path := "repos/o/r/pulls?state=closed&sort=updated&direction=desc&per_page=100"
	at := now.Add(time.Minute).Format(time.RFC3339)
	f := &fakeGHAPI{bodies: map[string]string{path: fmt.Sprintf(`[{"id":7,"number":3,"title":"修复","created_at":%q,"merged_at":%q,"user":{"login":"kai"}},{"id":8,"number":4,"title":"放弃","created_at":%q,"merged_at":null}]`, at, at, at)}}
	r := localRule{AutomationOptions: AutomationOptions{Event: "github.pr_merged", Place: "o/r"}}
	w := &autoWatch{}
	poll := func() []autoEvent {
		t.Helper()
		p := w.begin(now)
		events, err := ownedGitHubEvents(t.Context(), r, p.watchGitHub(f.run))
		if err != nil {
			t.Fatal(err)
		}
		w.end(p, nil, false)
		return events
	}
	events := poll()
	if len(events) != 1 || events[0].Subject != "3" || !events[0].At.Equal(now.Add(time.Minute)) || !strings.Contains(events[0].Text, "已合并") {
		t.Fatalf("first poll: %+v", events)
	}
	if w.every != AutoPollFast {
		t.Errorf("after a change: every %v", w.every)
	}
	now = now.Add(20 * time.Second)
	if events = poll(); len(events) != 0 || f.conds != 1 {
		t.Fatalf("unchanged poll: %+v, %d conditional", events, f.conds)
	}
	// Quiet for a while: it slows down, then reads everything anyway.
	now = now.Add(autoFastFor)
	poll()
	if w.every != AutoPollIdle {
		t.Errorf("idle: every %v", w.every)
	}
	last := f.asked[len(f.asked)-1]
	if strings.Contains(last, "If-None-Match") {
		t.Errorf("a full read sent %q", last)
	}
	for _, a := range f.asked {
		if strings.Contains(a, " user") {
			t.Errorf("pr_merged asked whose account it is: %q", a)
		}
	}
}

func TestAutomationPollBackoff(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	w := &autoWatch{}
	var got []time.Duration
	for range 5 {
		w.end(w.begin(now), errors.New("x"), false)
		got = append(got, w.every)
	}
	if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}; !slices.Equal(got, want) {
		t.Errorf("backoff %v", got)
	}
	w.end(w.begin(now), errAutoLimited{"GitHub", now.Add(20 * time.Minute)}, false)
	if w.every != 20*time.Minute {
		t.Errorf("limited: %v", w.every)
	}
	p := w.begin(now)
	if !p.whole {
		t.Error("after an error everything is read")
	}
	w.end(p, nil, true)
	if w.every != AutoPollLive || w.fails != 0 {
		t.Errorf("live: %v", w.every)
	}
}

func TestAutomationRateLimits(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	reset := strconv.FormatInt(now.Add(30*time.Minute).Unix(), 10)
	p := (&autoWatch{}).begin(now)
	hdr := http.Header{"X-Ratelimit-Limit": {"5000"}, "X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {reset}}
	var limited errAutoLimited
	if err := p.limits("GitHub", 403, hdr); !errors.As(err, &limited) || !limited.until.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("spent: %v", err)
	}
	hdr.Set("X-Ratelimit-Remaining", "100")
	if err := p.limits("GitHub", 200, hdr); err != nil || p.slow != 5*time.Minute {
		t.Errorf("low: %v, slow %v", err, p.slow)
	}
	status, h, body, ok := parseGHAnswer("HTTP/1.1 304 Not Modified\r\nETag: \"x\"\r\nLink: <a>; rel=\"next\"\r\n\r\n")
	if !ok || status != 304 || h.Get("Etag") != `"x"` || body != "" {
		t.Errorf("parse: %d %v %q %v", status, h, body, ok)
	}
	if _, _, _, ok := parseGHAnswer("gh: not found"); ok {
		t.Error("parsed an error")
	}
}

// Linear is asked only for its latest change while nothing changes, and
// slowed down by its own allowance headers.
func TestAutomationLinearLatestAndLimits(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	latest, limited := "n1", false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if limited {
			w.Header().Set("X-RateLimit-Requests-Reset", strconv.FormatInt(now.Add(15*time.Minute).UnixMilli(), 10))
			w.WriteHeader(429)
			io.WriteString(w, `{"errors":[{"extensions":{"code":"RATELIMITED"}}]}`)
			return
		}
		w.Header().Set("X-RateLimit-Requests-Limit", "1500")
		w.Header().Set("X-RateLimit-Requests-Remaining", "20")
		w.Header().Set("X-RateLimit-Requests-Reset", strconv.FormatInt(now.Add(2*time.Minute).UnixMilli(), 10))
		if !strings.Contains(string(body), "first: 1") {
			t.Errorf("not a latest query: %s", body)
		}
		fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"notifications":{"nodes":[{"id":%q}]}}}`, latest)
	}))
	defer srv.Close()
	r := localRule{AutomationOptions: AutomationOptions{Event: "linear.mentioned"}}
	w := &autoWatch{}
	p := w.begin(now)
	a, err := linearLatest(t.Context(), r, "key", srv.URL, p)
	if err != nil || p.same("linear", autoMark{etag: a}) {
		t.Fatal(a, err)
	}
	if p.slow != 2*time.Minute {
		t.Errorf("slow %v", p.slow)
	}
	w.end(p, nil, false)
	p = w.begin(now.Add(time.Minute))
	b, _ := linearLatest(t.Context(), r, "key", srv.URL, p)
	if !p.same("linear", autoMark{etag: b}) {
		t.Error("unchanged latest read as a change")
	}
	latest = "n2"
	b, _ = linearLatest(t.Context(), r, "key", srv.URL, p)
	if p.same("linear", autoMark{etag: b}) {
		t.Error("new notification missed")
	}
	limited = true
	_, err = linearLatest(t.Context(), r, "key", srv.URL, p)
	var lim errAutoLimited
	if !errors.As(err, &lim) || !lim.until.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("limited: %v", err)
	}
	w.end(p, err, false)
	if w.every != 14*time.Minute {
		t.Errorf("waits for the reset: %v", w.every)
	}
}

// With no team named, a mention from any team starts a run.
func TestAutomationLinearMentionAnyTeam(t *testing.T) {
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	at := now.Add(time.Minute).Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, `{"data":{"viewer":{"id":"me"},"notifications":{"nodes":[
			{"id":"n1","type":"issueMention","createdAt":%q,"actor":{"id":"k","name":"Kai"},"issue":{"id":"i1","identifier":"OPS-1","title":"甲","team":{"key":"OPS"}}},
			{"id":"n2","type":"issueCommentMention","createdAt":%q,"actor":{"id":"j","name":"Jo"},"issue":{"id":"i2","identifier":"WEB-1","title":"乙","team":{"key":"WEB"}},"comment":{"body":"@me"}},
			{"id":"n3","type":"issueNewComment","createdAt":%q,"issue":{"id":"i3","identifier":"WEB-2","team":{"key":"WEB"}}}]}}}`, at, at, at)
	}))
	defer srv.Close()
	for place, want := range map[string]int{"": 2, "web": 1} {
		r := localRule{AutomationOptions: AutomationOptions{Event: "linear.mentioned", Place: place}}
		events, err := linearEvents(t.Context(), r, "key", now, srv.URL)
		if err != nil || len(events) != want {
			t.Errorf("team %q: %d events, %v", place, len(events), err)
		}
	}
	o := AutomationOptions{Event: "linear.mentioned"}
	if err := o.validate(now, bots.Trigger{Card: "提及", Prompt: "看看"}, false); err != nil {
		t.Errorf("any team refused: %v", err)
	}
	o = AutomationOptions{Event: "linear.assigned"}
	if err := o.validate(now, bots.Trigger{Card: "提及", Prompt: "看看"}, false); err == nil {
		t.Error("assigned needs a team")
	}
}

// Every template's event is one the automation page can save.
func TestAutomationTemplateEvents(t *testing.T) {
	n := 0
	for _, tp := range bots.Templates {
		e, ok := tp.EventRule()
		if !ok {
			continue
		}
		n++
		in := AutomationInput{Name: e.Task, Prompt: e.Prompt, TZ: "Local", Token: "lin_api_key", Options: AutomationOptions{Event: e.Event, Place: "o/r"}}
		if strings.HasPrefix(e.Event, "linear.") {
			in.Options.Place = "ENG"
		}
		if err := CheckEventInput(in); err != nil {
			t.Errorf("%s: %v", tp.Name, err)
		}
		if e.Event == "github.pr_merged" && tp.Name != "部署观察" {
			t.Errorf("%s merges", tp.Name)
		}
	}
	if n < 8 {
		t.Errorf("only %d templates start on an event", n)
	}
	in := AutomationInput{Name: "x", Prompt: "y", Options: AutomationOptions{Event: "linear.assigned", Place: "ENG"}}
	if CheckEventInput(in) == nil {
		t.Error("a Linear rule without a token")
	}
	in = AutomationInput{Name: "x", Prompt: "y", Options: AutomationOptions{Event: "github.pr_merged", Place: "not a repo"}}
	if CheckEventInput(in) == nil {
		t.Error("a bad repository")
	}
}

func TestAutomationLiveProblems(t *testing.T) {
	for said, want := range map[string]string{
		`unknown command "webhook" for "gh"`:                 "gh extension install",
		"Error: Hook already exists on this repository":      "只允许一个",
		"HTTP 404: Not Found (https://api.github.com/repos)": "管理权限",
		"error receiving json event":                         "稍后自动重连",
	} {
		if got := liveProblem(said).Error(); !strings.Contains(got, want) {
			t.Errorf("%q: %q", said, got)
		}
	}
	o := AutomationOptions{Event: "linear.assigned", Place: "ENG", Realtime: true}
	if o.validate(time.Now(), bots.Trigger{Card: "x", Prompt: "x"}, false) == nil {
		t.Error("Linear rule with realtime")
	}
}
