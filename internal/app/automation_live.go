package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// GitHub can tell a computer with no public address of a repository's events:
// its CLI's official extension cli/gh-webhook adds a webhook to the
// repository and receives it over a connection of its own. Only someone who
// manages the repository may, one at a time, and GitHub means it for testing,
// so it is the owner's choice for each automation and only says when to look:
// what happened is still read as it is without it, with the same checks.

// liveEvents are the webhook events that may be news to each kind of rule.
var liveEvents = map[string][]string{
	"github.pr_opened":    {"pull_request"},
	"github.pr_merged":    {"pull_request"},
	"github.issue_opened": {"issues"},
	"github.comment":      {"issue_comment", "pull_request_review_comment"},
	"github.review":       {"pull_request_review"},
	"github.ci_failed":    {"workflow_run"},
	"github.tag":          {"create"},
	"github.watch":        {"pull_request", "pull_request_review", "pull_request_review_comment", "issue_comment", "check_suite", "status"},
}

// autoLive is one repository's connection, shared by its rules.
type autoLive struct {
	place, ws, events string
	rules             []string // by revision
	cancel            context.CancelFunc
	up, waking        bool
	problem           string
	fails             int
	retry             time.Time
}

// autoWakeDelay is for a burst, and for GitHub's API to catch up.
var autoWakeDelay = 2 * time.Second

func liveKey(place string) string { return strings.ToLower(place) }

// syncAutoLive keeps one connection for each repository that rules ask it of.
func (a *App) syncAutoLive(ctx context.Context, rules []localRule) {
	want := map[string]*autoLive{}
	for _, r := range rules {
		if !r.Realtime || liveEvents[r.Event] == nil {
			continue
		}
		l := want[liveKey(r.Place)]
		if l == nil {
			l = &autoLive{place: r.Place, ws: r.Trigger.Workspace}
			want[liveKey(r.Place)] = l
		}
		l.rules = append(l.rules, r.Revision)
		list := append(strings.Split(l.events, ","), liveEvents[r.Event]...)
		slices.Sort(list)
		l.events = strings.Trim(strings.Join(slices.Compact(list), ","), ",")
	}
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	for key, l := range st.live {
		if w := want[key]; w == nil || w.events != l.events || w.ws != l.ws {
			if l.cancel != nil {
				l.cancel()
				if w != nil { // GitHub takes the next one once this one is gone
					w.retry = a.now().Add(5 * time.Second)
				}
			}
			delete(st.live, key)
		}
	}
	if st.live == nil {
		st.live = map[string]*autoLive{}
	}
	for key, w := range want {
		l := st.live[key]
		if l == nil {
			l = w
			st.live[key] = l
		}
		l.rules = w.rules
		if st.closed || l.cancel != nil || a.now().Before(l.retry) {
			continue
		}
		run, cancel := context.WithCancel(ctx)
		l.cancel = cancel
		st.runs.Add(1)
		go func() {
			defer st.runs.Done()
			defer cancel()
			err := a.runAutoLive(run, l)
			st.mu.Lock()
			defer st.mu.Unlock()
			if l.up {
				l.fails = 0
			}
			l.cancel, l.up, l.problem = nil, false, err.Error()
			l.fails++
			l.retry = a.now().Add(min(time.Minute<<min(l.fails-1, 4), 15*time.Minute))
			if errors.Is(err, errNoLiveExtension) {
				l.retry = a.now().Add(time.Minute) // looking again costs nothing
			}
		}()
	}
}

var errNoLiveExtension = errors.New("实时接收需要先安装 gh 的官方扩展：gh extension install cli/gh-webhook")

// runAutoLive holds the connection until it ends or ctx does.
func (a *App) runAutoLive(ctx context.Context, l *autoLive) error {
	bin, dir, env := a.autoGH(ctx, l.ws)
	if bin == "" {
		return errors.New("未找到 GitHub CLI，请安装 gh")
	}
	cmd := exec.Command(bin, "webhook", "forward", "--repo="+l.place, "--events="+l.events)
	proctree.OwnProcessGroup(cmd)
	proctree.NoWindow(cmd)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Env = append(append(os.Environ(), env...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	// The payloads go to standard output. That there is one is all that is
	// used of it. The extension says on standard error once GitHub is
	// sending.
	up := make(chan struct{}, 1)
	said := &tailWriter{ready: func() {
		select {
		case up <- struct{}{}:
		default:
		}
	}}
	cmd.Stderr = said
	cmd.Stdout = wakeWriter(func() { a.wakeAutoLive(l) })
	if err := proctree.StartContained(cmd); err != nil {
		return errors.New("实时接收未能启动")
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	for {
		select {
		case <-up:
			a.bots.auto.mu.Lock()
			l.up, l.problem = true, ""
			a.bots.auto.mu.Unlock()
			a.botsChanged()
			a.wakeAutoLive(l) // what came while it was connecting
		case <-ctx.Done():
			// Asked to, the CLI closes its connection itself.
			interruptTree(cmd)
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
			}
			proctree.EndContained(cmd)
			return ctx.Err()
		case <-ended:
			proctree.EndContained(cmd)
			a.botsChanged()
			return liveProblem(said.String())
		}
	}
}

func liveProblem(said string) error {
	said = strings.ToLower(said)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(said, w) })
	}
	switch {
	case has("extension install", "unknown command"):
		return errNoLiveExtension
	case has("already exists"):
		return errors.New("这个仓库已有另一个实时接收，GitHub 只允许一个")
	case has("403", "404", "scope", "admin"):
		return errors.New("实时接收需要仓库管理权限，且 gh 登录时允许管理 Webhook")
	}
	return errors.New("实时接收已断开，稍后自动重连")
}

// wakeAutoLive has the repository's rules look now.
func (a *App) wakeAutoLive(l *autoLive) {
	st := &a.bots.auto
	st.mu.Lock()
	defer st.mu.Unlock()
	if l.waking || st.closed {
		return
	}
	l.waking = true
	time.AfterFunc(autoWakeDelay, func() {
		st.mu.Lock()
		l.waking = false
		for _, rev := range l.rules {
			if st.busy[rev] {
				if w := st.watch[rev]; w != nil {
					w.woken = true
				}
			} else {
				delete(st.next, rev)
			}
		}
		st.mu.Unlock()
		a.kickBots()
	})
}

type wakeWriter func()

func (w wakeWriter) Write(p []byte) (int, error) {
	if len(bytes.TrimSpace(p)) > 0 {
		w()
	}
	return len(p), nil
}

// tailWriter keeps the end of what is written, and calls ready each time the
// extension says it is forwarding.
type tailWriter struct {
	mu    sync.Mutex
	b     []byte
	ready func()
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	from := max(len(w.b)-64, 0)
	w.b = append(w.b, p...)
	if w.ready != nil && bytes.Contains(bytes.ToLower(w.b[from:]), []byte("forwarding webhook events")) {
		w.ready()
		w.b = w.b[:0] // said once per connection
	}
	if n := len(w.b) - 4096; n > 0 {
		w.b = append([]byte(nil), w.b[n:]...)
	}
	return len(p), nil
}

func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.b)
}
