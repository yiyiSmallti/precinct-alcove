//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A stand-in for gh and its webhook extension: it says it is forwarding,
// prints one payload, then waits to be stopped.
const fakeGHWebhook = `#!/bin/sh
printf '%s\n' "$@" > "$0.args"
echo 'notice: no --url specified; printing webhook payloads to stdout' >&2
echo 'Forwarding Webhook events from GitHub...' >&2
sleep 1
echo '{"action":"opened"}'
exec sleep 30
`

func TestAutomationLiveWakesRules(t *testing.T) {
	a, _ := autoTestApp(t)
	gh := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(gh, []byte(fakeGHWebhook), 0o755); err != nil {
		t.Fatal(err)
	}
	userGHCache.Lock()
	savedPath, savedAt := userGHCache.path, userGHCache.at
	userGHCache.path, userGHCache.at = gh, time.Now()
	userGHCache.Unlock()
	t.Cleanup(func() {
		userGHCache.Lock()
		userGHCache.path, userGHCache.at = savedPath, savedAt
		userGHCache.Unlock()
	})
	delay := autoWakeDelay
	autoWakeDelay = 10 * time.Millisecond
	t.Cleanup(func() { autoWakeDelay = delay })

	rules := []localRule{
		{AutomationOptions: AutomationOptions{Event: "github.pr_merged", Place: "o/r", Realtime: true}, Revision: "a"},
		{AutomationOptions: AutomationOptions{Event: "github.comment", Place: "O/R", Realtime: true}, Revision: "b"},
		{AutomationOptions: AutomationOptions{Event: "github.tag", Place: "o/r"}, Revision: "c"}, // polled only
	}
	st := &a.bots.auto
	st.mu.Lock()
	st.next = map[string]time.Time{"a": time.Now().Add(time.Hour), "b": time.Now().Add(time.Hour), "c": time.Now().Add(time.Hour)}
	st.mu.Unlock()
	a.syncAutoLive(t.Context(), rules)

	check := func() AutoCheck {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.checkLocked(rules[0])
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st.mu.Lock()
		_, woken := st.next["a"]
		_, wokenB := st.next["b"]
		_, plain := st.next["c"]
		st.mu.Unlock()
		if !woken && !wokenB && check().Live {
			if !plain {
				t.Error("a rule without realtime was woken")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not woken: %+v", check())
		}
		time.Sleep(20 * time.Millisecond)
	}
	args, err := os.ReadFile(gh + ".args")
	if err != nil {
		t.Fatal(err)
	}
	want := "webhook\nforward\n--repo=o/r\n--events=issue_comment,pull_request,pull_request_review_comment\n"
	if string(args) != want {
		t.Errorf("one connection for the repository, got args %q", args)
	}

	// No rule asks for it any more: the connection ends.
	a.syncAutoLive(t.Context(), rules[2:])
	st.mu.Lock()
	n := len(st.live)
	st.mu.Unlock()
	if n != 0 || check().Live {
		t.Errorf("still connected: %d", n)
	}
}

func TestAutomationLiveMissingExtension(t *testing.T) {
	a, _ := autoTestApp(t)
	gh := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\necho 'unknown command \"webhook\" for \"gh\"' >&2\nexit 1\n"
	if err := os.WriteFile(gh, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	userGHCache.Lock()
	savedPath, savedAt := userGHCache.path, userGHCache.at
	userGHCache.path, userGHCache.at = gh, time.Now()
	userGHCache.Unlock()
	t.Cleanup(func() {
		userGHCache.Lock()
		userGHCache.path, userGHCache.at = savedPath, savedAt
		userGHCache.Unlock()
	})
	r := localRule{AutomationOptions: AutomationOptions{Event: "github.watch", Place: "o/r", Subject: "1", Realtime: true}, Revision: "w"}
	a.syncAutoLive(t.Context(), []localRule{r})
	st := &a.bots.auto
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st.mu.Lock()
		c := st.checkLocked(r)
		st.mu.Unlock()
		if strings.Contains(c.LiveProblem, "cli/gh-webhook") && !c.Live {
			if c.Every != AutoPollFast {
				t.Errorf("still polled: %v", c.Every)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%+v", c)
		}
	}
}
