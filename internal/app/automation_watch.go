package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// How often a GitHub or Linear rule asks its source. Asking is cheap: GitHub
// answers a conditional request that finds nothing new without counting it,
// and Linear is asked for its latest change only.
const (
	AutoPollFast = 15 * time.Second // something happened in the last autoFastFor
	AutoPollIdle = 30 * time.Second
	AutoPollLive = time.Minute // GitHub itself says when to look
	autoFastFor  = 10 * time.Minute
	// autoFullEvery is how often everything is read anyway, in case a
	// service said nothing changed when something did.
	autoFullEvery = 5 * time.Minute
	// autoTagPages is how many pages of tags are asked one by one.
	autoTagPages = 5
)

// errUnchanged is a source with nothing new since the last poll. What it
// listed then was taken then, so there is nothing to take again.
var errUnchanged = errors.New("unchanged")

// errAutoLimited is a service that wants no more requests for now.
type errAutoLimited struct {
	service string
	until   time.Time
}

func (e errAutoLimited) Error() string {
	return fmt.Sprintf("%s 接口用量已到上限，%s 后再查", e.service, e.until.Local().Format("15:04"))
}

// autoMark is how one request was last answered.
type autoMark struct {
	etag string
	more bool   // a page follows
	head string // a pull request's latest commit
}

// autoWatch is what one rule's polls remember between them, in memory only:
// after a restart the first poll reads everything.
type autoWatch struct {
	marks         map[string]autoMark
	changed, full time.Time
	fails         int
	every         time.Duration
	woken         bool // asked to look again while a poll was under way
}

// autoPoll is one poll's part of it. Its marks are kept only once its events
// are saved.
type autoPoll struct {
	old, fresh map[string]autoMark
	whole      bool // read everything, whatever the marks say
	changed    bool
	slow       time.Duration
	now        time.Time
}

func (w *autoWatch) begin(now time.Time) *autoPoll {
	return &autoPoll{old: w.marks, fresh: map[string]autoMark{}, now: now, whole: w.marks == nil || now.Sub(w.full) >= autoFullEvery}
}

func (w *autoWatch) end(p *autoPoll, err error, live bool) {
	if err != nil {
		w.marks = nil
		w.fails++
		w.every = min(time.Minute<<min(w.fails-1, 3), 5*time.Minute)
		var limited errAutoLimited
		if errors.As(err, &limited) {
			w.every = min(max(limited.until.Sub(p.now), time.Minute), time.Hour)
		}
		return
	}
	w.fails, w.marks = 0, p.fresh
	if p.whole {
		w.full = p.now
	}
	if p.changed {
		w.changed = p.now
	}
	switch {
	case live:
		w.every = AutoPollLive
	case p.now.Sub(w.changed) < autoFastFor:
		w.every = AutoPollFast
	default:
		w.every = AutoPollIdle
	}
	w.every = max(w.every, p.slow)
}

// same records how a request was answered this time, and is whether that is
// how it was answered last time.
func (p *autoPoll) same(key string, m autoMark) bool {
	p.fresh[key] = m
	if m.etag != "" && p.old[key].etag == m.etag {
		return true
	}
	p.changed = true
	return false
}

// runGH also returns what gh printed when it failed: with -i that includes
// the answer's status.
func runGH(ctx context.Context, bin, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	proctree.NoWindow(cmd)
	cmd.Dir, cmd.WaitDelay = dir, time.Second
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	out, err := cmd.Output()
	return string(out), err
}

var errAutoGitHub = errors.New("GitHub 轮询失败，请检查 gh 登录状态和仓库权限")

// watchGitHub makes conditional requests of gh's reads: one that finds
// nothing new returns errUnchanged.
func (p *autoPoll) watchGitHub(run func(context.Context, ...string) (string, error)) ghQuery {
	plain := func(ctx context.Context, args ...string) ([]byte, error) {
		out, err := run(ctx, args...)
		if err != nil {
			return nil, errAutoGitHub
		}
		return []byte(out), nil
	}
	// ask reads one page of path, or nil when it is as it was.
	ask := func(ctx context.Context, path string) ([]byte, autoMark, error) {
		args := []string{"api", "-i", path}
		last := p.old[path]
		if last.etag != "" && !p.whole {
			args = append(args, "-H", "If-None-Match: "+last.etag)
		}
		out, err := run(ctx, args...)
		status, hdr, body, ok := parseGHAnswer(out)
		if !ok {
			return nil, last, errAutoGitHub
		}
		if limited := p.limits("GitHub", status, hdr); limited != nil {
			return nil, last, limited
		}
		if status == http.StatusNotModified && len(args) > 3 {
			p.same(path, last)
			return nil, last, nil
		}
		if status != http.StatusOK || err != nil {
			return nil, last, errAutoGitHub
		}
		m := autoMark{etag: hdr.Get("ETag"), more: strings.Contains(hdr.Get("Link"), `rel="next"`)}
		var pr struct{ Head struct{ SHA string } }
		if json.Unmarshal([]byte(body), &pr) == nil {
			m.head = pr.Head.SHA
		}
		p.same(path, m)
		return []byte(body), m, nil
	}
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "pr" {
			if !p.prChanged(ctx, args, ask) {
				return nil, errUnchanged
			}
			return plain(ctx, args...)
		}
		if args[0] != "api" || args[1] == "user" {
			return plain(ctx, args...)
		}
		all, path := slices.Contains(args, "--paginate"), args[1]
		if all && p.old[path].more && p.old[fmt.Sprint(path, "&page=", autoTagPages)].more {
			// Too many pages to ask one by one.
			p.fresh[path], p.fresh[fmt.Sprint(path, "&page=", autoTagPages)] = autoMark{more: true}, autoMark{more: true}
			p.slow = max(p.slow, time.Minute)
			return plain(ctx, args...)
		}
		var out []byte
		for n, page := 1, path; ; page = fmt.Sprint(path, "&page=", n) {
			body, m, err := ask(ctx, page)
			if err != nil {
				return nil, err
			}
			out = append(out, body...)
			if !all || !m.more {
				break
			}
			if n == autoTagPages {
				p.slow = max(p.slow, time.Minute)
				return plain(ctx, args...)
			}
			n++
		}
		if len(out) == 0 {
			return nil, errUnchanged
		}
		return out, nil
	}
}

// prChanged is whether what `gh pr` would say may have changed. gh reads it
// through GraphQL, which has no conditional requests, so the same things are
// asked of REST first.
func (p *autoPoll) prChanged(ctx context.Context, args []string, ask func(context.Context, string) ([]byte, autoMark, error)) bool {
	repo := "repos/" + args[slices.Index(args, "-R")+1]
	if args[1] == "list" {
		body, _, err := ask(ctx, repo+"/pulls?state=all&sort=updated&direction=desc&per_page=50")
		return err != nil || body != nil
	}
	body, m, err := ask(ctx, repo+"/pulls/"+args[2])
	changed := err != nil || body != nil
	if m.head != "" && strings.Contains(args[len(args)-1], "statusCheckRollup") {
		for _, ep := range []string{"/check-runs?per_page=100", "/status?per_page=100"} {
			body, _, err := ask(ctx, repo+"/commits/"+m.head+ep)
			changed = changed || err != nil || body != nil
		}
	}
	return changed
}

var ghStatusLine = regexp.MustCompile(`^HTTP/[0-9.]+ ([0-9]{3})[^\n]*\n`)

// parseGHAnswer reads what `gh api -i` prints: a status line, the headers, an
// empty line and the body.
func parseGHAnswer(out string) (status int, hdr http.Header, body string, ok bool) {
	m := ghStatusLine.FindStringSubmatch(out)
	if m == nil {
		return 0, nil, "", false
	}
	status, _ = strconv.Atoi(m[1])
	hdr = http.Header{}
	rest := out[len(m[0]):]
	for {
		line, after, found := strings.Cut(rest, "\n")
		if !found {
			return 0, nil, "", false
		}
		rest = after
		if line = strings.TrimSuffix(line, "\r"); line == "" {
			return status, hdr, rest, true
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			hdr.Add(textproto.TrimString(k), textproto.TrimString(v))
		}
	}
}

// limits slows down when little of the allowance is left, for the owner's
// other uses of the same account, and says when nothing is.
func (p *autoPoll) limits(service string, status int, hdr http.Header) error {
	num := func(key string) (int64, bool) {
		n, err := strconv.ParseInt(hdr.Get(key), 10, 64)
		return n, err == nil
	}
	left, known := num("X-RateLimit-Remaining")
	reset := p.now.Add(5 * time.Minute)
	if at, ok := num("X-RateLimit-Reset"); ok {
		reset = time.Unix(at, 0)
	}
	if status == http.StatusTooManyRequests || status == http.StatusForbidden && (known && left == 0 || hdr.Get("Retry-After") != "") {
		if sec, ok := num("Retry-After"); ok {
			reset = p.now.Add(time.Duration(min(sec, 3600)) * time.Second)
		}
		return errAutoLimited{service, reset}
	}
	if total, ok := num("X-RateLimit-Limit"); ok && known && left*10 < total {
		p.slow = max(p.slow, min(reset.Sub(p.now), 5*time.Minute))
	}
	return nil
}

// AutoCheck is how an automation learns of its events.
type AutoCheck struct {
	// Every is about how often the source is asked.
	Every time.Duration `json:"every,omitempty"`
	// Live is whether GitHub is telling Alcove of changes at the moment, and
	// LiveProblem why not, for one that is meant to.
	Live        bool   `json:"live,omitempty"`
	LiveProblem string `json:"liveProblem,omitempty"`
}

func (r localRule) polled() bool {
	return strings.HasPrefix(r.Event, "github.") || strings.HasPrefix(r.Event, "linear.")
}

// checkLocked is r's entry on the page. The caller holds st.mu.
func (st *automationState) checkLocked(r localRule) AutoCheck {
	if !r.polled() {
		return AutoCheck{}
	}
	check := AutoCheck{Every: AutoPollFast}
	if w := st.watch[r.Revision]; w != nil && w.every > 0 {
		check.Every = w.every
	}
	if l := st.live[liveKey(r.Place)]; r.Realtime && l != nil {
		check.Live, check.LiveProblem = l.up, l.problem
	}
	return check
}
