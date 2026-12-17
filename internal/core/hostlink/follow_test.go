package hostlink

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func quickRetries(t *testing.T, n int) {
	real := delays
	delays = make([]time.Duration, n)
	t.Cleanup(func() { delays = real })
}

// With the attempts spent while the network was down, its return starts over.
func TestRetryWhenNetworkReturns(t *testing.T) {
	dir := fakeSSH(t, `echo x >> "$HOME/tries"
if [ -f "$HOME/online" ]; then echo 'ALCOVE-READY testhost'; exec cat; fi
echo 'ssh: Could not resolve hostname dev' >&2
exit 255`)
	quickRetries(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	target := Target{"ssh", "dev"}
	tries := func() int { b, _ := os.ReadFile(filepath.Join(dir, "tries")); return strings.Count(string(b), "x") }
	if err := (Link{Target: target}).Follow(ctx, nil, func(error, time.Duration) {}); err == nil || ctx.Err() != nil || tries() != 3 {
		t.Fatal("without a wake it gives up", err, tries())
	}
	wake := make(chan struct{}, 1)
	var waits []time.Duration
	connected := false
	err := (Link{Target: target, Wake: wake}).Follow(ctx, func(io.ReadWriteCloser, string) error {
		connected = true
		cancel()
		return nil
	}, func(_ error, d time.Duration) {
		if waits = append(waits, d); d != UntilWake {
			return
		}
		if len(waits) > 3 { // still down at the first wake
			os.WriteFile(filepath.Join(dir, "online"), nil, 0600)
		}
		wake <- struct{}{}
	})
	if !connected || err != context.Canceled || !slices.Equal(waits, []time.Duration{0, 0, UntilWake, 0, 0, UntilWake}) {
		t.Fatal(connected, err, waits)
	}
}

// A wake cuts the current wait short.
func TestWakeSkipsWait(t *testing.T) {
	fakeSSH(t, `echo 'ssh: No route to host' >&2
exit 255`)
	real := delays
	delays = []time.Duration{3600, 3600}
	defer func() { delays = real }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wake := make(chan struct{}, 1)
	n := 0
	(Link{Target: Target{"ssh", "dev"}, Wake: wake}).Follow(ctx, nil, func(error, time.Duration) {
		if n++; n == 3 {
			cancel()
			return
		}
		wake <- struct{}{}
	})
	if n != 3 {
		t.Fatal(n)
	}
}

// After a hard drop the old sshd session still holds the remote port. The
// next connection ends it, and tries the forward again.
func TestReconnectFreesRemoteForward(t *testing.T) {
	dir := fakeSSH(t, `PATH="$HOME:/usr/bin:/bin"; export PATH
echo $$ > "$HOME/sshd.pid"
if kill -0 "$(cat "$HOME/stale.pid")" 2>/dev/null; then
  echo 'Warning: remote port forwarding failed for listen port 9090' >&2
fi
echo x >> "$HOME/dials"
for last do :; done
sh -c "$last"`)
	// Stands in for the old session's sshd; reaped, so that it can end.
	stale := exec.Command("sleep", "300")
	if err := stale.Start(); err != nil {
		t.Fatal(err)
	}
	defer stale.Process.Kill()
	ended := make(chan struct{})
	go func() { stale.Wait(); close(ended) }()
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("stale.pid", strconv.Itoa(stale.Process.Pid), 0600)
	// The remote's ps: the fake ssh and the stale process are its sshds.
	write("ps", `#!/bin/sh
case "$2" in
 comm=) case "$4" in "$(cat "$HOME/sshd.pid")"|"$(cat "$HOME/stale.pid")") echo sshd ;; *) echo sh ;; esac ;;
 ppid=) exec /bin/ps "$@" ;;
 lstart=) if [ "$4" = "$(cat "$HOME/stale.pid")" ]; then echo "Thu Dec  3 10:00:00 2026 "; else echo "Thu Dec 17 10:00:00 2026"; fi ;;
esac
`, 0700)
	write(".alcove-host/current/alcove", `#!/bin/sh
# ALCOVE-READY
case "$2" in attach) echo 'ALCOVE-READY testhost'; cat ;; esac
`, 0700)
	link := Link{Target: Target{"ssh", "dev"}, Forwards: "R:9090:localhost:3000", Client: "this-desktop"}
	dials := func() int { b, _ := os.ReadFile(filepath.Join(dir, "dials")); return strings.Count(string(b), "x") }

	// Nothing recorded: the port may be anybody's, and nothing is ended.
	conn, _, err := link.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if !strings.Contains(InfoOf(conn).Warning, "9090") || dials() != 1 {
		t.Fatal(InfoOf(conn), dials())
	}
	records, _ := filepath.Glob(filepath.Join(dir, ".alcove-host", "links", "*"))
	if len(records) != 1 {
		t.Fatal("the connection was not recorded", records)
	}
	// Another process got the number since: left alone.
	record := func(since string) {
		os.WriteFile(records[0], []byte(strconv.Itoa(stale.Process.Pid)+"\n"+since+"\n"), 0600)
	}
	record("Wed Dec 2 10:00:00 2026")
	if conn, _, err = link.Dial(t.Context()); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	select {
	case <-ended:
		t.Fatal("ended a process that is not ours")
	default:
	}
	record("Thu Dec 3 10:00:00 2026")
	before := dials()
	if conn, _, err = link.Dial(t.Context()); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if w := InfoOf(conn).Warning; w != "" || dials() != before+2 {
		t.Fatal(w, dials()-before)
	}
	<-ended
}

// An attempt stuck on the network from before the computer slept is replaced,
// unless it waits for the user's answer.
func TestWakeReplacesStuckDial(t *testing.T) {
	dir := fakeSSH(t, `echo x >> "$HOME/tries"
if [ -f "$HOME/hung" ]; then echo 'ALCOVE-READY testhost'; exec cat; fi
touch "$HOME/hung"
exec sleep 60`)
	real := staleDial
	staleDial = 0
	defer func() { staleDial = real }()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	wake := make(chan struct{}, 1)
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(dir, "hung")); err == nil {
				wake <- struct{}{}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	connected := false
	(Link{Target: Target{"ssh", "dev"}, Wake: wake}).Follow(ctx, func(c io.ReadWriteCloser, _ string) error {
		connected = true
		cancel()
		return nil
	}, func(err error, _ time.Duration) { t.Error("counted as a failure", err) })
	if b, _ := os.ReadFile(filepath.Join(dir, "tries")); !connected || string(b) != "x\nx\n" {
		t.Fatal(connected, string(b))
	}
}
