//go:build !windows

package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSupervisorCrashDrainAndReap(t *testing.T) {
	dir := t.TempDir()
	script := `read -r init
printf '{"jsonrpc":"2.0","id":1,"result":{}}\n'
read -r prompt
sleep 60 &
echo $! >child
printf '{"jsonrpc":"2.0","method":"session.status","params":{"status":"running","sessionId":"chat-1"}}\n'
printf '{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"chat-1","event":{"type":"turn/end"}}}\n'
exit 3`
	spec := LaunchSpec{Cwd: dir, Command: "/bin/sh", Args: []string{"-c", script}}
	seen := make(chan string, 4)
	exit := make(chan error, 2)
	manager := Manager{OnEvent: func(id string, e Event) { seen <- e.Method }, OnExit: func(k Key, id string, err error) { exit <- err }}
	defer manager.StopAll()
	p, err := manager.Ensure(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	_, _ = p.PromptText(ctx, "chat-1", "start")
	select {
	case err := <-exit:
		var crash *Crash
		if !errors.As(err, &crash) || crash.Delay != time.Second || len(seen) != 2 || <-seen != "session.status" || <-seen != "session.event" {
			t.Fatalf("lost final event or crash: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("child held stdout open")
	}
	pid, err := os.ReadFile(filepath.Join(dir, "child"))
	if err != nil || !gone(strings.TrimSpace(string(pid))) {
		t.Fatalf("child left: %s %v", pid, err)
	}
}

func TestSupervisorWindowAndStop(t *testing.T) {
	now := time.Now()
	m := Manager{}
	for i, delay := range []time.Duration{time.Second, 2 * time.Second, 0, time.Second} {
		c := m.crashLocked(Key{}, now.Add(time.Duration(i)*time.Second), nil)
		if c.Delay != delay {
			t.Fatalf("attempt %d: %v", i, c)
		}
	}
	if m.crashLocked(Key{}, now.Add(7*time.Minute), nil).Delay != time.Second {
		t.Fatal("stale crash")
	}
	spec, _ := invFake(t)
	ch := make(chan error, 1)
	m.OnExit = func(k Key, id string, err error) { ch <- err }
	p, err := m.Ensure(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(p.Spec.Key()); err != nil {
		t.Fatal(err)
	}
	if err := <-ch; err != nil {
		t.Fatalf("intentional stop: %v", err)
	}
}

func TestSupervisorLaunchHints(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ cwd, command, want string }{
		{dir, filepath.Join(dir, "absent"), "程序"},
		{filepath.Join(dir, "absent"), "/bin/sh", "工作目录"},
	} {
		_, err := Launch(t.Context(), LaunchSpec{Cwd: tc.cwd, Command: tc.command})
		if err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("got %v", err)
		}
	}
}

func TestSupervisorDetachedDescendants(t *testing.T) {
	rows := []processRow{
		{pid: 1}, {pid: 2, parent: 1, group: 2}, {pid: 3, parent: 2, group: 2},
		{pid: 4, parent: 3, group: 4}, {pid: 5, parent: 4, group: 4},
		{pid: 6, parent: 1, group: 6}, {pid: 7, parent: 1, group: 2},
	}
	found := descendants(rows, []int{2, 6})
	if len(found[2]) != 4 || len(found[6]) != 0 {
		t.Fatal(found)
	}
}
